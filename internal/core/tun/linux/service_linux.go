package linux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"openwe/internal/core"
	"openwe/internal/core/tun"
	"openwe/internal/core/xray"
	"openwe/internal/profile"
)

const (
	socketPath  = "/run/openwe/control.sock"
	requestSize = 128 * 1024
)

type session struct {
	mu                         sync.Mutex
	state                      core.Snapshot
	events                     []core.ServiceEvent
	cancel                     context.CancelFunc
	done                       chan struct{}
	binary                     string
	info                       core.Info
	cleanupErr                 error
	maintenance                bool
	resumeAfterVPN             bool
	verifyInternet, recovering bool
	journal                    tun.IntentJournal
	intent                     tun.Intent
}

func RunService(ctx context.Context, uid int, binary string) error {
	if os.Geteuid() != 0 || uid <= 0 || !filepath.IsAbs(binary) {
		return errors.New("службе Linux нужны root, UID пользователя и абсолютный путь к Xray")
	}
	dir := filepath.Dir(socketPath)
	infoDir, err := os.Lstat(dir)
	if err != nil || !infoDir.IsDir() || infoDir.Mode().Perm()&0022 != 0 || infoDir.Sys().(*syscall.Stat_t).Uid != 0 {
		return errors.New("папка системного сокета должна принадлежать root")
	}
	lock, err := os.OpenFile(filepath.Join(dir, "service.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errors.New("не удалось открыть блокировку службы Openwe")
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("служба Openwe уже работает")
	}
	if info, err := os.Lstat(socketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("путь сокета Openwe уже занят")
		}
		if err := os.Remove(socketPath); err != nil {
			return errors.New("не удалось очистить предыдущий сокет Openwe")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		return errors.New("не удалось открыть сокет службы Openwe")
	}
	defer listener.Close()
	if err := os.Chmod(socketPath, 0600); err != nil {
		return err
	}
	if err := os.Chown(socketPath, uid, -1); err != nil {
		return err
	}
	info, _ := xray.Probe(ctx, binary)
	info.XrayTUN = info.Version == xrayVersion
	info.VLESSTUN = info.XrayTUN
	s := &session{binary: binary, info: info, state: core.Snapshot{Mode: "tun", State: "disconnected"}}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	s.journal = tun.IntentJournal{Path: filepath.Join(dir, "connection-intent.json"), Boot: strings.TrimSpace(string(boot)), Owner: fmt.Sprint(uid)}
	if intent, ok := s.journal.Load(); ok {
		_ = s.startSession(intent.Profile, intent.Name, intent.ResumeAfterVPN, false, true)
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	defer func() {
		if done := s.stop(); done != nil {
			<-done
		}
	}()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		// Requests are short and serialized. Tunnel I/O runs in the session.
		serve(conn, uid, s)
	}
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if sockErr != nil {
		return 0, sockErr
	}
	return cred.Uid, nil
}

func serve(conn *net.UnixConn, owner int, s *session) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if uid, err := peerUID(conn); err != nil || int(uid) != owner {
		return
	}
	decoder := json.NewDecoder(io.LimitReader(conn, requestSize))
	decoder.DisallowUnknownFields()
	var req tun.ServiceRequest
	if decoder.Decode(&req) != nil {
		return
	}
	var err error
	switch req.Operation {
	case "status":
	case "connect":
		if req.Profile == nil || req.Name != profile.SafeName(req.Name) {
			err = errors.New("некорректный профиль")
		} else {
			err = s.start(*req.Profile, req.Name, req.ResumeAfterVPN, req.VerifyInternet)
		}
	case "resume-vpn":
		err = s.setResumePreference(req.ResumeAfterVPN)
	case "disconnect":
		s.mu.Lock()
		err = s.journal.Clear()
		s.mu.Unlock()
		s.stop()
	case "prepare-maintenance", "cancel-maintenance":
		err = s.setMaintenance(req.Operation == "prepare-maintenance")
	default:
		err = errors.New("неизвестная операция службы Linux")
	}
	s.mu.Lock()
	if req.Operation == "disconnect" && err == nil {
		err = s.cleanupErr
	}
	result := tun.ServiceReply{State: s.state, Info: s.info, Events: append([]core.ServiceEvent(nil), s.events...)}
	s.mu.Unlock()
	if err != nil {
		result.Error = err.Error()
	}
	_ = json.NewEncoder(conn).Encode(result)
}

func (s *session) transition(state, text string) {
	s.state.State, s.state.Error = state, ""
	level := "INFO"
	switch state {
	case "connected":
		level = "OK"
	case "error":
		level = "ERR"
		s.state.Error = text
		state = "failed"
	case "waiting-vpn":
		state = "waiting"
	}
	if text != "" {
		state += " — " + text
	}
	s.addEvent(level, state)
}

func (s *session) addEvent(level, text string) {
	if len(s.events) == 50 {
		s.events = s.events[1:]
	}
	s.events = append(s.events, core.ServiceEvent{Time: time.Now(), Message: text, Level: level})
}

func (s *session) start(p profile.Profile, name string, resume, verifyInternet bool) error {
	return s.startSession(p, name, resume, verifyInternet, false)
}

func (s *session) startSession(p profile.Profile, name string, resume, verifyInternet, restoring bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.info.XrayTUN {
		return errors.New("службе Linux нужен Xray " + xrayVersion)
	}
	if s.done != nil {
		return errors.New("соединение уже существует")
	}
	if s.maintenance {
		return errors.New("системная служба Openwe обновляется")
	}
	if s.cleanupErr != nil {
		s.cleanupErr = verifyNetworkReleased()
		if s.cleanupErr != nil {
			return s.cleanupErr
		}
	}
	intent := tun.Intent{Profile: p, Name: name, ResumeAfterVPN: resume}
	if err := s.journal.Save(intent); err != nil {
		return errors.New("не удалось сохранить состояние подключения")
	}
	s.intent, s.verifyInternet, s.recovering = intent, verifyInternet, restoring
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancel, s.done = cancel, done
	s.resumeAfterVPN = resume
	s.state = core.Snapshot{Mode: "tun", ProfileName: name, ProfileID: core.ProfileID(p)}
	s.transition("starting", name)
	go s.run(ctx, p, done, verifyInternet)
	return nil
}

func (s *session) setResumePreference(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done != nil && s.state.State != "stopping" {
		intent := s.intent
		intent.ResumeAfterVPN = enabled
		var err error
		if !enabled && s.state.State == "waiting-vpn" {
			err = s.journal.Clear()
		} else {
			err = s.journal.Save(intent)
		}
		if err != nil {
			return errors.New("не удалось сохранить состояние подключения")
		}
		s.intent = intent
	}
	s.resumeAfterVPN = enabled
	if !enabled && s.state.State == "waiting-vpn" {
		s.transition("stopping", "")
		s.cancel()
	}
	return nil
}

func (s *session) setMaintenance(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if enabled && (s.done != nil || s.cleanupErr != nil ||
		(s.state.State != "disconnected" && s.state.State != "error")) {
		return errors.New("сначала отключите Openwe или отмените ожидание")
	}
	s.maintenance = enabled
	return nil
}

func (s *session) stop() <-chan struct{} {
	return s.requestStop(verifyNetworkReleased)
}

func (s *session) requestStop(checkReleased func() error) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil {
		if s.cleanupErr != nil {
			s.cleanupErr = checkReleased()
			if s.cleanupErr != nil {
				return nil
			}
		}
		if s.state.State != "disconnected" {
			s.state = core.Snapshot{Mode: "tun"}
			s.transition("disconnected", "")
		}
		return nil
	}
	if s.state.State != "stopping" {
		s.transition("stopping", "")
	}
	s.cancel()
	return s.done
}

func (s *session) run(ctx context.Context, p profile.Profile, done chan struct{}, verifyInternet bool) {
	s.runSession(ctx, done, func(startup context.Context) (error, error) {
		return s.tunnel(ctx, startup, p, verifyInternet)
	}, func(ctx context.Context) error {
		ip, err := exec.LookPath("ip")
		if err != nil {
			return errors.New("для проверки маршрутов нужен ip из iproute2")
		}
		_, err = resolveUplink(ctx, p, ip)
		return err
	}, time.Second)
}

func (s *session) runSession(ctx context.Context, done chan struct{}, attempt func(context.Context) (error, error), checkUplink func(context.Context) error, interval time.Duration) {
	cause, cleanupErr := s.runUntilStopped(ctx, attempt, checkUplink, interval)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(done)
	stopped := ctx.Err() != nil
	s.cancel()
	s.cancel, s.done = nil, nil
	if !stopped {
		_ = s.journal.Clear()
	}
	s.cleanupErr = cleanupErr
	s.state.Endpoint = ""
	switch {
	case cleanupErr != nil:
		s.transition("error", cleanupErr.Error())
	case !stopped && s.state.YieldedToVPN && errors.Is(cause, errForeignVPN):
		s.state = core.Snapshot{Mode: "tun", YieldedToVPN: true}
		s.transition("disconnected", cause.Error())
	case !stopped && cause != nil:
		s.transition("error", cause.Error())
	default:
		s.state = core.Snapshot{Mode: "tun"}
		s.transition("disconnected", "")
	}
}

func (s *session) tunnel(ctx, startup context.Context, p profile.Profile, verifyInternet bool) (cause, cleanupErr error) {
	start, finish := context.WithTimeout(startup, 15*time.Second)
	defer finish()
	config, link, err := prepareTUN(start, p, s.binary)
	if err != nil {
		return err, nil
	}
	if start.Err() != nil {
		return start.Err(), nil
	}
	cmd := exec.Command(s.binary, "run", "-c", "stdin:")
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(config)
	if err := cmd.Start(); err != nil {
		return errors.New("не удалось запустить Xray"), nil
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() {
		stopWorker(cmd.Process, exited)
		cleanupErr = verifyNetworkReleased()
	}()
	ip, err := exec.LookPath("ip")
	if err != nil {
		return errors.New("iproute2 недоступен"), nil
	}
	capture6 := tun.PlanIPv6(p, link.nativeIPv6, link.ipv6).Capture
	var latency time.Duration
	err = waitForTunnel(start, exited, func(probe context.Context) error {
		if err := verifyRoutes(probe, ip, link, capture6); err != nil {
			return err
		}
		if err := verifyResolver(probe); err != nil {
			return err
		}
		if !verifyInternet {
			return nil
		}
		var err error
		latency, err = tun.CheckProfileHTTPS(probe, p.Type)
		return err
	})
	finish()
	if err != nil {
		return err, nil
	}
	s.mu.Lock()
	if ctx.Err() == nil {
		s.state.Endpoint = interfaceName
		s.state.ConnectedAt = time.Now()
		if verifyInternet {
			s.state.Latency, s.state.CheckedAt = latency, s.state.ConnectedAt
		}
		s.transition("connected", s.state.ProfileName)
	}
	s.mu.Unlock()

	return s.monitorTUN(ctx, p, ip, link, capture6, exited, !verifyInternet), nil
}

func verifyNetworkReleased() error {
	if _, err := net.InterfaceByName(interfaceName); err == nil {
		return errors.New("после остановки Xray остался интерфейс Openwe")
	}
	return nil
}

func (s *session) monitorTUN(ctx context.Context, p profile.Profile, ip string, link uplink, capture6 bool, exited <-chan struct{}, checkStartup bool) error {
	var health <-chan tun.HTTPSResult
	if checkStartup {
		var finishHealth func()
		health, finishHealth = tun.CheckProfileHTTPSInBackground(ctx, p.Type)
		defer finishHealth()
	}

	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	failed := 0
	last := time.Now()
	lastBoot := bootElapsed()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-exited:
			return fmt.Errorf("%w: процесс Xray завершился", tun.ErrTransient)
		case result := <-health:
			health = nil
			s.recordInternetCheck(ctx, result)
		case <-tick.C:
			now, boot := time.Now(), bootElapsed()
			woke := lastBoot > 0 && boot-lastBoot-now.Sub(last) > 2*time.Second
			last, lastBoot = now, boot
			if woke {
				if err := s.checkAfterWake(ctx, p, ip, link, capture6, exited); err != nil {
					return err
				}
				failed = 0
				continue
			}
			probe, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := verifyRoutes(probe, ip, link, capture6)
			cancel()
			if errors.Is(err, errForeignVPN) {
				return err
			}
			if err == nil {
				failed = 0
			} else if failed++; failed >= 2 {
				return fmt.Errorf("%w: %v", errRebuildNetwork, err)
			}
		}
	}
}

func (s *session) checkAfterWake(ctx context.Context, p profile.Profile, ip string, link uplink, capture6 bool, exited <-chan struct{}) error {
	s.mu.Lock()
	if ctx.Err() == nil {
		s.transition("recovering", "проверка сети после сна Linux")
	}
	s.mu.Unlock()
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var latency time.Duration
	err := waitForTunnel(check, exited, func(probe context.Context) error {
		if err := verifyRoutes(probe, ip, link, capture6); err != nil {
			return err
		}
		if err := verifyResolver(probe); err != nil {
			return err
		}
		var err error
		latency, err = tun.CheckProfileHTTPS(probe, p.Type)
		return err
	})
	if err != nil {
		if errors.Is(err, errForeignVPN) {
			return err
		}
		return fmt.Errorf("%w: %v", errRebuildNetwork, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() == nil {
		s.state.Latency, s.state.CheckedAt = latency, time.Now()
		s.transition("connected", "HTTPS проверен после сна Linux")
	}
	return nil
}

// CLOCK_BOOTTIME advances during suspend while Go's monotonic clock does not.
func bootElapsed() time.Duration {
	var clock unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &clock) != nil {
		return 0
	}
	return time.Duration(clock.Nano())
}

// Connectivity outside the machine can be temporarily unavailable at login.
func (s *session) recordInternetCheck(ctx context.Context, result tun.HTTPSResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.state.State != "connected" {
		return
	}
	if result.Err != nil {
		s.addEvent("WARN", result.Err.Error())
		return
	}
	s.state.Latency, s.state.CheckedAt = result.Latency, time.Now()
}

func verifyRoutes(ctx context.Context, ip string, link uplink, capture6 bool) error {
	name, err := routeInterface(ctx, ip, link.peer)
	if err != nil || name != link.name {
		if err == nil && name != interfaceName && errors.Is(checkUplinkKind(ctx, ip, name), errForeignVPN) {
			return errForeignVPN
		}
		return errors.New("потерян физический маршрут к серверу Xray")
	}
	for _, address := range publicTargets {
		if address == link.peer || address.Is6() && !capture6 {
			continue
		}
		name, err = routeInterface(ctx, ip, address)
		if err != nil || name != interfaceName {
			if err == nil && errors.Is(checkUplinkKind(ctx, ip, name), errForeignVPN) {
				return errForeignVPN
			}
			return fmt.Errorf("системный маршрут %s через Openwe не подтверждён", address)
		}
	}
	return nil
}

// Xray installs routes before transferring DNS to the new link.
func verifyResolver(ctx context.Context) error {
	resolver, err := exec.LookPath("resolvectl")
	if err != nil {
		return errors.New("resolvectl недоступен")
	}
	wantDNS := netip.MustParsePrefix(addressIPv4).Addr().Next().String()
	for _, setting := range []struct{ command, value string }{
		{"dns", wantDNS}, {"domain", "~."},
	} {
		output, err := exec.CommandContext(ctx, resolver, setting.command, interfaceName).Output()
		_, values, _ := strings.Cut(string(output), "):")
		if err != nil || !slices.Contains(strings.Fields(values), setting.value) {
			return errors.New("systemd-resolved ещё не переключил DNS на Openwe")
		}
	}
	return nil
}

func waitForTunnel(ctx context.Context, exited <-chan struct{}, check func(context.Context) error) error {
	tick := time.NewTicker(180 * time.Millisecond)
	defer tick.Stop()
	lastErr := errors.New("Linux не подтвердил запуск TUN")
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", errTUNStartupTimeout, lastErr)
		case <-exited:
			return errors.New("Xray завершился при запуске TUN")
		case <-tick.C:
		}
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := check(probe)
		cancel()
		if err == nil || errors.Is(err, errForeignVPN) {
			return err
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %v", errTUNStartupTimeout, err)
		}
		lastErr = err
	}
}

func stopWorker(process *os.Process, exited <-chan struct{}) {
	select {
	case <-exited:
		return
	default:
	}
	_ = process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
		_ = process.Kill()
		<-exited
	}
}
