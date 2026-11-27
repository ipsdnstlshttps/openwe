//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"openwe/internal/core/tun"
	"os"
	"regexp"
	"strings"
	"time"
)

const socketResetAnchor = "com.apple/000.egg_kill_old_sockets"
const socketResetPath = "/private/var/db/etherquic/tcp-reset.json"

func installSocketReset(ctx context.Context, iface string, peer netip.AddrPort) error {
	root, err := systemPF(ctx, "", "-sr")
	if err != nil || !validPFRoot(root) {
		return errors.New("не подтверждён системный PF anchor для TCP-фильтра")
	}
	list, err := systemPF(ctx, "", "-s", "Interfaces", "-v")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(list, "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == iface && strings.Contains(line, "skip") {
			return errors.New("PF пропускает физический интерфейс")
		}
	}
	device, err := net.InterfaceByName(iface)
	if err != nil {
		return err
	}
	addresses, err := device.Addrs()
	if err != nil {
		return err
	}
	var sources []netip.Addr
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err == nil && prefix.Addr().IsGlobalUnicast() {
			sources = append(sources, prefix.Addr())
		}
	}
	if len(sources) == 0 {
		return errors.New("физический интерфейс не имеет подходящих IP для TCP-фильтра")
	}
	peerFamily := "inet"
	if peer.Addr().Is6() {
		peerFamily = "inet6"
	}
	rules := fmt.Sprintf("pass out quick on %s %s proto { tcp udp } from any to %s port %d user 0 keep state (if-bound)\n", iface, peerFamily, peer.Addr(), peer.Port())
	// Local destinations are intentionally direct, including flows macOS
	// routes through the physical interface without handing them to Xray.
	rules += fmt.Sprintf("pass out quick on %s inet to { %s } keep state (if-bound)\n", iface, strings.Join(tun.LocalIPv4, ", "))
	rules += fmt.Sprintf("pass out quick on %s inet6 to { %s } keep state (if-bound)\n", iface, strings.Join(tun.LocalIPv6, ", "))
	for _, ip := range sources {
		family := "inet"
		if ip.Is6() {
			family = "inet6"
		}
		rules += fmt.Sprintf("block return-rst out quick on %s %s proto tcp from %s to any\n", iface, family, ip)
	}
	if _, err := systemPF(ctx, rules, "-n", "-a", socketResetAnchor, "-f", "-"); err != nil {
		return err
	}
	existing, err := systemPF(ctx, "", "-a", socketResetAnchor, "-sr")
	if err != nil {
		return err
	}
	if strings.Contains(existing, "pass ") || strings.Contains(existing, "block ") {
		return errors.New("TCP anchor Openwe уже содержит правила")
	}
	output, err := systemPF(ctx, "", "-E")
	if err != nil {
		return err
	}
	match := regexp.MustCompile(`(?i)token\s*:\s*([0-9]+)`).FindStringSubmatch(output)
	if len(match) != 2 {
		return errors.New("PF не вернул токен TCP-фильтра")
	}
	token := match[1]
	if err := saveGuard(socketResetPath, guardJournal{PID: os.Getpid(), BootID: dnsBootID(), Token: token}); err != nil {
		return errors.Join(err, releaseSocketResetToken(token))
	}
	if _, err := systemPF(ctx, rules, "-a", socketResetAnchor, "-f", "-"); err != nil {
		return err
	}
	loaded, err := systemPF(ctx, "", "-a", socketResetAnchor, "-sr")
	if err != nil || !strings.Contains(loaded, "block return-rst") {
		return errors.New("PF не подтвердил загрузку правил TCP-фильтра")
	}
	info, err := systemPF(ctx, "", "-s", "info")
	if err != nil || !strings.Contains(info, "Status: Enabled") {
		return errors.New("PF не подтвердил включение TCP-фильтра")
	}
	for _, source := range sources {
		if _, err := systemPF(ctx, "", "-k", source.String()); err != nil {
			return err
		}
	}
	return nil
}

func releaseSocketResetToken(token string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := systemPF(ctx, "", "-X", token)
	return err
}
