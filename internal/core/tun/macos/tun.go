//go:build darwin

package macos

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"openwe/internal/core"
	"openwe/internal/core/socks5"
	"openwe/internal/core/tun"
	"openwe/internal/core/xray"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"openwe/internal/profile"
)

// TUN uses a separate elevated worker. The UI never runs as administrator.
// A private control socket is also a lifetime lease: EOF stops the core.
type TUN struct {
	sessionLauncher   func(context.Context, profile.Profile, netip.Addr) (net.Conn, error)
	releaseNetwork    func(context.Context) error
	Binary            string
	mu                sync.Mutex
	op                sync.Mutex
	state             core.Snapshot
	stoppedState      core.Snapshot
	conn              net.Conn
	done              chan struct{}
	directDiagnostics *diagnostics
}

func (t *TUN) Probe(ctx context.Context) (core.Info, error) {
	info, err := xray.Probe(ctx, t.Binary)
	info.WireGuard = true
	info.XrayTUN = true
	return info, err
}
func (t *TUN) Validate(ctx context.Context, p profile.Profile) error {
	return xray.ValidateProfile(ctx, t.Binary, p)
}
func (t *TUN) Snapshot() core.Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	if t.directDiagnostics != nil {
		s.DirectDiagnostics = t.directDiagnostics.DirectSummary()
	}
	s.Mode = "tun"
	if s.State == "" {
		s.State = "disconnected"
	}
	return s
}
func (t *TUN) set(s core.Snapshot) { t.mu.Lock(); t.state = s; t.mu.Unlock() }
func shellQuote(s string) string   { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

var errXrayStartupTimeout = errors.New("таймаут запуска Xray TUN")

func (t *TUN) Start(ctx context.Context, p profile.Profile) error {
	t.op.Lock()
	defer t.op.Unlock()
	t.mu.Lock()
	active := t.conn != nil
	t.mu.Unlock()
	if active {
		return errors.New("сетевой worker уже запущен; сначала /disconnect")
	}
	requestCtx := ctx
	budget := 3 * time.Second
	if p.Type == "vless" {
		budget = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	started := time.Now()
	stageStarted := started
	var timings []string
	finishStage := func(name string) {
		now := time.Now()
		timings = append(timings, fmt.Sprintf("%s %.2f с", name, now.Sub(stageStarted).Seconds()))
		stageStarted = now
	}
	t.set(core.Snapshot{State: "starting"})
	retrySafe := true
	fail := func(msg string) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = errXrayStartupTimeout.Error() + "; " + msg
		}
		t.set(core.Snapshot{State: "error", Error: msg, Progress: strings.Join(timings, "; ")})
		if retrySafe && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: %s", errXrayStartupTimeout, msg)
		}
		return errors.New(msg)
	}
	if t.sessionLauncher == nil {
		return fail("системный помощник Openwe недоступен")
	}
	if err := releasePFAnchor(ctx, systemPF, socketResetPath, socketResetAnchor); err != nil {
		return fail("не удалось снять предыдущий TCP-фильтр Openwe: " + err.Error())
	}
	// Refuse to replace another VPN's routes. Never stop other applications.
	probe, finish := context.WithTimeout(ctx, time.Second)
	otherVPN, _ := MacOSVPNActive(probe)
	finish()
	if otherVPN {
		_ = fail(errForeignVPNService.Error())
		return errForeignVPNService
	}
	transport, err := resolveTransport(ctx, p, lookupRoute, net.DefaultResolver.LookupNetIP)
	if err != nil {
		failure := fail(err.Error())
		if errors.Is(err, errForeignTUN) {
			return errForeignVPNService
		}
		if errors.Is(err, errTransportNotReady) && requestCtx.Err() == nil {
			return err
		}
		return failure
	}
	physicalInterface, peer := transport.iface, transport.addr
	dns := tun.TunnelDNS
	nativeIPv6 := p.Routes != nil && publicIPv6OnUplink(physicalInterface)
	ipv6 := tun.PlanIPv6(p, nativeIPv6, true)
	if err := t.checkRuntimeConfig(ctx, p); err != nil {
		return fail(err.Error())
	}
	conn, err := t.sessionLauncher(ctx, p, peer)
	if err != nil {
		return fail(err.Error())
	}
	retrySafe = false
	diagnostic := &diagnostics{started: make(chan struct{})}
	done := make(chan struct{})
	t.mu.Lock()
	t.conn = conn
	if p.Routes != nil {
		t.directDiagnostics = diagnostic
	} else {
		t.directDiagnostics = nil
	}
	t.done = done
	t.mu.Unlock()
	var socketResetOwned bool // guarded by t.mu
	go func() {
		io.Copy(diagnostic, conn)
		conn.Close()
		var workerErr error
		if !diagnostic.CleanExit() {
			workerErr = errors.New("worker cleanup unconfirmed")
		}
		t.mu.Lock()
		var socketResetErr error
		if socketResetOwned {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			socketResetErr = releasePFAnchor(releaseCtx, systemPF, socketResetPath, socketResetAnchor)
			cancel()
		}
		t.conn = nil
		wasActive := t.state.State == "connected" || t.state.State == "recovering"
		if socketResetErr != nil {
			t.state = core.Snapshot{State: "error", Error: "не удалось снять TCP-фильтр Openwe: " + socketResetErr.Error()}
		} else if t.state.State == "stopping" && workerErr != nil {
			t.state = core.Snapshot{State: "error", Error: "worker не завершил очистку сети; DNS восстановится при следующем подключении"}
		} else if t.state.State == "stopping" {
			t.state = t.stoppedState
		} else if wasActive {
			t.state = core.Snapshot{State: "error", RebuildNetwork: true, Error: "сетевой worker завершился"}
		} else {
			t.state = core.Snapshot{State: "error", Error: "сетевой worker завершился"}
		}
		t.mu.Unlock()
		close(done)
	}()
	cleanup := func(msg string) error {
		if ctx.Err() != nil {
			conn.SetWriteDeadline(time.Now().Add(time.Second))
			conn.Write([]byte("stop\n"))
		}
		closeTUNControlWrite(conn)
		select {
		case <-done:
			retrySafe = diagnostic.CleanExit()
			if snap := t.Snapshot(); strings.Contains(snap.Error, "не удалось снять TCP-фильтр Openwe") {
				msg += "; " + snap.Error
				retrySafe = false
			}
		case <-time.After(50 * time.Second):
		}
		if p.Type == "xray-warp" {
			msg += "; " + diagnostic.WireGuardSummary()
			if !retrySafe {
				msg += "; worker не подтвердил очистку сети"
			}
		}
		return fail(msg)
	}
	select {
	case <-diagnostic.started:
		finishStage("worker и настройка сети")
	case <-done:
		retrySafe = diagnostic.CleanExit()
		if reason := diagnostic.Reason(); reason != "" {
			if p.Type == "xray-warp" {
				reason += "; " + diagnostic.WireGuardSummary()
			}
			return fail(reason)
		}
		message := "не удалось создать TUN; сетевой worker завершился"
		if p.Type == "xray-warp" {
			message += "; " + diagnostic.WireGuardSummary()
		}
		return fail(message)
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return cleanup("worker не подтвердил готовность")
		}
		return cleanup("подключение отменено")
	case <-time.After(35 * time.Second):
		return cleanup("таймаут создания TUN")
	}
	name := findXrayTUNInterface()
	if name == "" {
		return cleanup("Xray не создал ожидаемый интерфейс TUN")
	}
	if current, err := transportForAddress(ctx, peer, lookupRoute); err != nil || current.iface != physicalInterface {
		if errors.Is(err, errForeignTUN) {
			return cleanup(err.Error())
		}
		startErr := cleanup("после поднятия TUN потерян прямой маршрут к серверу")
		if retrySafe && requestCtx.Err() == nil {
			return fmt.Errorf("%w: %v", errTransportNotReady, startErr)
		}
		return startErr
	}
	finishStage("маршрут к серверу")
	if ctx.Err() != nil {
		return cleanup("проверка готовности прервана")
	}
	t.mu.Lock()
	if t.conn == nil {
		t.mu.Unlock()
		return fail("TUN завершился во время проверки")
	}
	if ipv6.Fallback {
		timings = append(timings, "публичный IPv6 через профиль")
	} else if !ipv6.Capture {
		timings = append(timings, "нет публичного IPv6 через сеть или профиль")
	}
	// The TCP reset filter belongs to full-tunnel sessions. In split
	// mode, Xray's direct connections share the physical egress with
	// existing application connections.
	if p.Routes == nil {
		var peerPort uint16
		if p.Type == "vless" {
			peerPort = p.VLESS.Port
		} else {
			warp, peerErr := p.XrayWARP()
			if peerErr != nil {
				t.mu.Unlock()
				return cleanup(peerErr.Error())
			}
			peerPort = warp.Remote.Port()
		}
		// Commit the PF policy only after local TUN setup. The
		// worker-exit path releases it even when the tunnel exits unexpectedly.
		socketResetOwned = true
		pfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		pfErr := installSocketReset(pfCtx, physicalInterface, netip.AddrPortFrom(peer, peerPort))
		cancel()
		if pfErr != nil || errors.Is(ctx.Err(), context.Canceled) {
			t.mu.Unlock()
			if pfErr != nil {
				return cleanup("не удалось настроить TCP-фильтр Openwe: " + pfErr.Error())
			}
			return cleanup("подключение отменено")
		}
		finishStage("TCP-фильтр PF")
	}
	t.state = core.Snapshot{State: "connected", Endpoint: name, ConnectedAt: time.Now()}
	t.state.Progress = fmt.Sprintf("подключение %.2f с (%s)", time.Since(started).Seconds(), strings.Join(timings, "; "))
	t.mu.Unlock()
	// The worker owns its copied config, so the private request can be removed.
	// The helper connection remains the worker lifetime lease.
	go t.monitorRoutes(conn, done, name, dns, p, physicalInterface, ipv6, nativeIPv6, peer)
	return nil
}
func (t *TUN) checkRuntimeConfig(ctx context.Context, p profile.Profile) error {
	data, err := xrayTUNConfig(p)
	if err != nil {
		return errors.New("не удалось подготовить TUN")
	}
	return xray.ValidateConfig(ctx, t.Binary, data)
}

// Close only the write half so the worker can still report DNS/PF cleanup.
func closeTUNControlWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok && half.CloseWrite() == nil {
		return
	}
	conn.Close()
}

func (t *TUN) Stop(ctx context.Context) error {
	t.op.Lock()
	defer t.op.Unlock()
	return t.stopLocked(ctx)
}

func (t *TUN) finishMonitoredTUN(conn net.Conn, reason error) {
	t.op.Lock()
	defer t.op.Unlock()
	t.mu.Lock()
	conflict := t.shouldYieldTUN(reason)
	rebuild := !conflict && !errors.Is(reason, errDNSReplaced)
	changedUplink := errors.Is(reason, errUplinkChanged)
	ownsSession := t.conn == conn && (t.state.State == "recovering" || (conflict || changedUplink) && t.state.State == "connected")
	t.mu.Unlock()
	if !ownsSession {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	if rebuild {
		// Publish the restart intent atomically with successful worker cleanup.
		// The background watcher must never see a plain disconnect in between.
		_ = t.stopLockedWithState(ctx, core.Snapshot{
			State: "disconnected", RebuildNetwork: true,
			Progress: "Пересоздание TUN после изменения сети: " + reason.Error(),
		})
		return
	}
	started := time.Now()
	if err := t.stopLocked(ctx); err != nil {
		return
	}
	if conflict {
		t.set(core.Snapshot{State: "disconnected", YieldedToVPN: true, Progress: fmt.Sprintf("Openwe отключён за %.2f с: %s", time.Since(started).Seconds(), reason)})
		return
	}
	t.set(core.Snapshot{State: "error", Error: "TUN остановлен: сеть не восстановилась; " + reason.Error()})
}

func (t *TUN) stopLocked(ctx context.Context) error {
	return t.stopLockedWithState(ctx, core.Snapshot{State: "disconnected"})
}

func (t *TUN) stopLockedWithState(ctx context.Context, stopped core.Snapshot) error {
	t.mu.Lock()
	conn, done := t.conn, t.done
	if conn == nil {
		if t.state.State == "error" && strings.Contains(t.state.Error, "очистку сети") {
			message := t.state.Error
			t.mu.Unlock()
			return errors.New(message)
		}
		t.state = stopped
		t.mu.Unlock()
		return nil
	}
	t.state.State = "stopping"
	t.stoppedState = stopped
	t.mu.Unlock()
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write([]byte("stop\n")); err != nil {
		conn.Close()
	} else {
		closeTUNControlWrite(conn)
	}
	// Stop Xray and release the TCP filter in parallel. A new VPN can already
	// be opening connections on the physical interface at this point.
	if t.sessionLauncher != nil {
		t.mu.Lock()
		if t.conn == conn {
			releaseCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			// The worker-exit path retries and reports an incomplete release.
			_ = releasePFAnchor(releaseCtx, systemPF, socketResetPath, socketResetAnchor)
			cancel()
		}
		t.mu.Unlock()
	}
	select {
	case <-done:
		if snapshot := t.Snapshot(); snapshot.State == "error" {
			return errors.New(snapshot.Error)
		}
		return nil
	case <-ctx.Done():
		return errors.New("ожидание остановки TUN прервано")
	case <-time.After(50 * time.Second):
		return errors.New("worker ещё завершает TUN")
	}
}

func runXrayTUNSession(conn net.Conn, config, binary []byte, enableIPv6 bool) (result int) {
	workerCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	go func() {
		// A stop frame or EOF ends the worker's lifetime.
		_, _ = bufio.NewReader(conn).ReadString('\n')
		stop()
	}()

	report := func(code string) int { io.WriteString(conn, "egg-worker: "+code+"\n"); return 1 }
	dir, err := os.MkdirTemp("/private/tmp", "egg-root-")
	if err != nil {
		return report("temp-directory")
	}
	defer os.RemoveAll(dir)
	corePath := filepath.Join(dir, "xray")
	configPath := filepath.Join(dir, "config.json")
	if os.WriteFile(corePath, binary, 0700) != nil || os.WriteFile(configPath, config, 0600) != nil {
		return report("session-write")
	}
	child := exec.Command(corePath, "run", "-c", configPath)
	child.Dir = dir
	xrayReady := make(chan struct{})
	child.Stdout = &xrayWorkerLog{control: conn, ready: xrayReady}
	child.Stderr = child.Stdout
	if err := child.Start(); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return report("core-exec-permission")
		}
		return report("core-exec")
	}
	exited := make(chan struct{})
	go func() { child.Wait(); close(exited) }()
	stopChild := func() {
		select {
		case <-exited:
			return
		default:
		}
		child.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(4 * time.Second):
			child.Process.Kill()
			<-exited
		}
	}
	defer stopChild()
	setup, cancel := context.WithTimeout(workerCtx, 12*time.Second)
	defer cancel()
	// Xray reports startup after its features install the system routes.
	select {
	case <-xrayReady:
	case <-exited:
		return report("core-exit")
	case <-setup.Done():
		if workerCtx.Err() != nil {
			return 0
		}
		return report("xray-start-timeout")
	}
	name := findXrayTUNInterface()
	if name == "" {
		return report("xray-interface")
	}
	if enableIPv6 {
		if err := exec.CommandContext(setup, "/sbin/ifconfig", name, "inet6", "fd66:6574:6871::1", "prefixlen", "64", "alias").Run(); err != nil {
			return report("xray-ipv6-address")
		}
	}
	restore, err := startTUNDNS(workerCtx, networkDNSCommand, dnsRecoveryPath, tun.TunnelDNS...)
	if err != nil {
		return report("dns-setup")
	}
	defer func() {
		stopChild()
		if restore() != nil {
			result = report("dns-restore")
		}
	}()
	exec.CommandContext(setup, "/usr/bin/dscacheutil", "-flushcache").Run()

	io.WriteString(conn, "egg-worker: network-ready\n")
	select {
	case <-exited:
		return report("core-exit")
	case <-workerCtx.Done():
		return 0
	}
}

func (t *TUN) TestProfile(ctx context.Context, p profile.Profile) (time.Duration, error) {
	return (&socks5.Proxy{Binary: t.Binary}).TestProfile(ctx, p)
}
