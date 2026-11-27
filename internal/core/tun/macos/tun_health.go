//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"openwe/internal/core/tun"
	"os/exec"
	"strings"
	"time"

	"openwe/internal/profile"
)

// Sample several public ranges on macOS and global IPv6.
// Route lookups send no packets. One successful destination cannot prove that
// the other half of IPv4, or IPv6, is routed through the same interface.
var tunRouteTargets = []string{"1.1.1.1", "2.2.2.2", "4.2.2.1", "9.9.9.9", "17.253.144.10", "32.1.1.1", "93.184.215.14", "203.0.113.1", "2606:4700:4700::1111", "2001:4860:4860::8888"}

type routeLookup func(context.Context, string) (string, error)

// Darwin defaults to AF_INET even when the destination looks like IPv6.
func routeArguments(target string) []string {
	args := []string{"-n", "get"}
	if strings.Contains(target, ":") {
		args = append(args, "-inet6")
	}
	return append(args, target)
}

func lookupRoute(ctx context.Context, target string) (string, error) {
	out, err := exec.CommandContext(ctx, "/sbin/route", routeArguments(target)...).Output()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "interface:" {
			return fields[1], nil
		}
	}
	return "", errors.New("missing route interface")
}

var errForeignTUN = errors.New("обнаружен другой активный VPN")

func checkTUNRoutes(ctx context.Context, name string, lookup routeLookup) error {
	return checkTUNRoutesFor(ctx, name, lookup, true)
}

func checkTUNRoutesFor(ctx context.Context, name string, lookup routeLookup, captureIPv6 bool, excluded ...netip.Addr) error {
	if !strings.HasPrefix(name, "utun") {
		return errors.New("интерфейс TUN не найден")
	}
	var routeErr error
	for _, target := range tunRouteTargets {
		if len(excluded) > 0 && netip.MustParseAddr(target) == excluded[0] {
			continue
		}
		if !captureIPv6 && strings.Contains(target, ":") {
			continue
		}
		iface, err := lookup(ctx, target)
		family := "IPv4"
		if strings.Contains(target, ":") {
			family = "IPv6"
		}
		switch {
		case err == nil && iface != name && strings.HasPrefix(iface, "utun"):
			return fmt.Errorf("%w: маршрут %s использует %s", errForeignTUN, family, iface)
		case err != nil && routeErr == nil:
			routeErr = errors.New("не удалось проверить маршрут " + family + " через TUN")
		case iface != name && routeErr == nil:
			routeErr = errors.New("маршрут " + family + " обходит TUN Openwe")
		}
		if ctx.Err() != nil {
			break
		}
	}
	return routeErr
}

const tunRecoveryWindow = 45 * time.Second

var (
	errTUNTraffic = errors.New("не подтверждён трафик через TUN")
	errTUNDNS     = errors.New("проверка системного DNS")
)

func (t *TUN) monitorRoutes(conn net.Conn, done <-chan struct{}, name string, dns []string, p profile.Profile, physicalInterface string, ipv6 tun.IPv6Policy, nativeIPv6 bool, peer netip.Addr) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	// Network Extension can start dialing before it publishes routes or DNS.
	// Observe its connection status independently of HTTPS recovery checks.
	vpnTick := time.NewTicker(400 * time.Millisecond)
	defer vpnTick.Stop()
	go t.monitorCompetingVPN(ctx, conn, vpnTick.C, MacOSVPNActive)
	checkNetwork := func(probeCtx context.Context) error {
		routeCtx, finish := context.WithTimeout(probeCtx, 3*time.Second)
		defer finish()
		if err := checkTUNRouting(routeCtx, name, dns, ipv6.Capture, peer); err != nil {
			return err
		}
		if err := checkSystemDNS(routeCtx, dns...); err != nil {
			return fmt.Errorf("%w: %w", errTUNDNS, err)
		}
		if p.Routes != nil && publicIPv6OnUplink(physicalInterface) != nativeIPv6 {
			return fmt.Errorf("%w: изменился IPv6", errUplinkChanged)
		}
		current, err := transportForAddress(routeCtx, peer, lookupRoute)
		if err != nil {
			return err
		}
		if current.iface != physicalInterface {
			return fmt.Errorf("%w: сменился физический интерфейс сервера", errUplinkChanged)
		}
		return nil
	}
	trafficVerified := false
	t.runTUNMonitor(ctx, conn, ticker.C, networkChanges(ctx), tunRecoveryWindow, func(probeCtx context.Context, recovering bool) (time.Duration, error) {
		if err := checkNetwork(probeCtx); err != nil {
			return 0, err
		}
		if trafficVerified && !recovering {
			return 0, nil
		}
		latency, err := tun.CheckProfileHTTPS(probeCtx, p.Type)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", errTUNTraffic, err)
		}
		if err := checkNetwork(probeCtx); err != nil {
			return 0, err
		}
		trafficVerified = true
		return latency, nil
	})
}

func (t *TUN) monitorCompetingVPN(ctx context.Context, conn net.Conn, ticks <-chan time.Time, probe func(context.Context) (bool, error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		active, err := probe(probeCtx)
		cancel()
		if ctx.Err() == nil && err == nil && active {
			t.finishMonitoredTUN(conn, errForeignVPNService)
			return
		}
	}
}

var errForeignVPNService = errors.New("другой VPN начал подключение")

var errUplinkChanged = errors.New("изменился физический маршрут туннеля")

func (t *TUN) shouldYieldTUN(err error) bool {
	return errors.Is(err, errForeignVPNService) || errors.Is(err, errForeignTUN)
}

func (t *TUN) runTUNMonitor(ctx context.Context, conn net.Conn, ticks <-chan time.Time, changes <-chan struct{}, recoveryWindow time.Duration, check func(context.Context, bool) (time.Duration, error)) {
	var recoveryDeadline time.Time
	var probeMissed bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		case <-changes:
		}
		recovering := !recoveryDeadline.IsZero()
		probeDeadline := time.Now().Add(tun.BackgroundHealthTimeout)
		if recovering && recoveryDeadline.Before(probeDeadline) {
			probeDeadline = recoveryDeadline
		}
		probeCtx, cancel := context.WithDeadline(ctx, probeDeadline)
		latency, err := check(probeCtx, recovering)
		cancel()
		if ctx.Err() != nil {
			return
		}
		t.mu.Lock()
		if t.conn != conn || (t.state.State != "connected" && t.state.State != "recovering") {
			t.mu.Unlock()
			return
		}
		switch {
		case err == nil:
			if recovering || probeMissed {
				t.state.State = "connected"
				t.state.Progress = "Проверка сети пройдена"
				recoveryDeadline = time.Time{}
			}
			if latency > 0 {
				t.state.CheckedAt = time.Now()
				t.state.Latency = latency
				if !recovering && !probeMissed {
					t.state.Progress = "HTTPS проверен"
				}
			}
			probeMissed = false
		case t.shouldYieldTUN(err) || errors.Is(err, errUplinkChanged):
			t.mu.Unlock()
			t.finishMonitoredTUN(conn, err)
			return
		case (errors.Is(err, errTUNTraffic) || errors.Is(err, errTUNDNS)) && !probeMissed && !recovering:
			probeMissed = true
			t.state.Progress = err.Error()
		default:
			if !recovering {
				recoveryDeadline = time.Now().Add(recoveryWindow)
			}
			if recovering && !time.Now().Before(recoveryDeadline) {
				t.mu.Unlock()
				t.finishMonitoredTUN(conn, err)
				return
			}
			t.state.State = "recovering"
			t.state.Progress = err.Error()
		}
		t.mu.Unlock()
	}
}

func checkTUNRouting(ctx context.Context, name string, dns []string, captureIPv6 bool, peer netip.Addr) error {
	if err := checkTUNRoutesFor(ctx, name, lookupRoute, captureIPv6, peer); err != nil {
		return err
	}
	for _, server := range dns {
		if server == tunnelDNS {
			continue
		}
		iface, err := lookupRoute(ctx, server)
		if err != nil || iface != name {
			return errors.New("маршрут к системному DNS через TUN не подтверждён")
		}
	}
	return nil
}
