package windows

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"openwe/internal/core/tun"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	win "golang.org/x/sys/windows"
	"openwe/internal/core"
	"openwe/internal/profile"
)

const (
	sessionStopTimeout = workerStartTimeout + workerStopTimeout + 5*time.Second
)

var errNetworkHeld = errors.New("Openwe ещё удерживает сетевые настройки")

var errResumeRebuild = errors.New("не удалось восстановить действующий TUN после сна")

type tunnelAttempt struct {
	cancel  context.CancelFunc
	done    chan struct{}
	resumed chan struct{}
}

type tunnelSession struct {
	executable     string
	mu             sync.Mutex
	attempt        *tunnelAttempt
	state          core.Snapshot
	stopErr        error
	events         []core.ServiceEvent
	resumeAfterVPN bool
	journal        tun.IntentJournal
	intent         tun.Intent
	routing        *routingDiagnostics
}

func (s *tunnelSession) snapshot() (core.Snapshot, []core.ServiceEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	if state.State == "" {
		state = core.Snapshot{Mode: "tun", State: "disconnected"}
	}
	events := slices.Clone(s.events)
	if s.routing != nil {
		if summary, ok := s.routing.summary(); ok {
			events = append(events, summary)
		}
	}
	return state, events
}

func (s *tunnelSession) transition(state, reason string) {
	s.state.State, s.state.Error = state, reason
	if state == "connected" || state == "recovering" {
		s.state.Error = ""
	}
	var level = "INFO"
	if state == "error" {
		state, level = "failed", "ERR"
	} else if state == "connected" {
		level = "OK"
	} else if state == "waiting-vpn" {
		state = "waiting"
	}
	if reason == "" {
		reason = s.state.ProfileName
	}
	if reason != "" {
		state += " — " + reason
	}
	s.recordEvent(state, level)
}

// recordEvent is called with mu held.
func (s *tunnelSession) recordEvent(message, level string) {
	if len(s.events) == 50 {
		s.events = s.events[1:]
	}
	s.events = append(s.events, core.ServiceEvent{Time: time.Now(), Message: message, Level: level})
}

func (s *tunnelSession) start(p profile.Profile, name string, resume, verifyInternet bool) error {
	return s.startSession(p, name, resume, verifyInternet, false)
}

func (s *tunnelSession) startSession(p profile.Profile, name string, resume, verifyInternet, restoring bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if len(name) > 240 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("некорректное имя профиля")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt != nil {
		return errors.New("соединение уже существует; сначала /disconnect")
	}
	intent := tun.Intent{Profile: p, Name: name, ResumeAfterVPN: resume}
	if err := s.journal.Save(intent); err != nil {
		return errors.New("не удалось сохранить состояние подключения")
	}
	s.intent = intent
	ctx, cancel := context.WithCancel(context.Background())
	attempt := &tunnelAttempt{cancel: cancel, done: make(chan struct{}), resumed: make(chan struct{}, 1)}
	s.attempt, s.stopErr = attempt, nil
	s.resumeAfterVPN = resume
	s.routing = nil
	s.state = core.Snapshot{Mode: "tun", ProfileName: name, ProfileID: core.ProfileID(p)}
	s.transition("starting", "")
	go s.run(ctx, attempt, p, verifyInternet, restoring)
	return nil
}

func (s *tunnelSession) setResumePreference(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt != nil && s.state.State != "stopping" {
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
	if !enabled && s.attempt != nil && s.state.State == "waiting-vpn" {
		s.transition("stopping", "")
		s.attempt.cancel()
	}
	return nil
}

func (s *tunnelSession) networkResumed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil || s.state.State != "connected" {
		return
	}
	s.transition("recovering", "проверка сети после сна Windows")
	// Coalesce wake events while validating the active session.
	select {
	case s.attempt.resumed <- struct{}{}:
	default:
	}
}

func (s *tunnelSession) requestStop() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil {
		if s.state.State == "error" && s.stopErr == nil {
			s.state = core.Snapshot{Mode: "tun"}
			s.transition("disconnected", "")
		}
		return nil
	}
	if s.state.State != "stopping" {
		s.transition("stopping", "")
	}
	s.attempt.cancel()
	return s.attempt.done
}

func (s *tunnelSession) run(ctx context.Context, attempt *tunnelAttempt, p profile.Profile, verifyInternet, recovering bool) {
	defer attempt.cancel()
	defer close(attempt.done)
	var lastResume time.Time
	var backoff tun.RecoveryDelay
	for {
		cause, stopErr := retryTunnelStart(ctx, time.Second, func(startup context.Context) (error, error) {
			return s.runOnce(ctx, startup, p, attempt.resumed, verifyInternet)
		}, func(next int, cause error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() == nil {
				s.routing = nil
				s.recordEvent(fmt.Sprintf("Повтор запуска Wintun %d/%d — %s", next, sessionStartAttempts, cause), "INFO")
			}
		})
		retryWake := stopErr == nil && ctx.Err() == nil && errors.Is(cause, errResumeRebuild)
		if retryWake {
			wait, cancel := context.WithTimeout(ctx, 25*time.Second)
			ready := waitForRecoveredUplink(wait, time.Second, func(check context.Context) error {
				_, _, _, err := resolveUplink(check, p)
				return err
			})
			cancel()
			if errors.Is(ready, errForeignVPN) {
				cause = ready
			}
		}
		s.mu.Lock()
		connectedFor := time.Duration(0)
		if !s.state.ConnectedAt.IsZero() {
			recovering = true
			connectedFor = time.Since(s.state.ConnectedAt)
		}
		if stopErr != nil && recovering && ctx.Err() == nil {
			s.state.Endpoint = ""
			s.transition("recovering", stopErr.Error())
			s.mu.Unlock()
			released := tun.AwaitNetworkRelease(ctx, verifyNetworkReleased)
			s.mu.Lock()
			if released && ctx.Err() == nil {
				s.restartLocked()
				s.mu.Unlock()
				continue
			}
		}
		var timeout startupTimeout
		retry := errors.Is(cause, errResumeRebuild) || (!verifyInternet || recovering) &&
			(errors.Is(cause, tun.ErrTransient) || errors.As(cause, &timeout) || recovering && errors.Is(cause, errNetworkHeld))
		if stopErr == nil && ctx.Err() == nil && retry {
			s.state.Endpoint = ""
			s.transition("recovering", cause.Error())
			s.mu.Unlock()
			ready := tun.WaitRecovery(ctx, backoff.Next(connectedFor, time.Second))
			s.mu.Lock()
			if ready && ctx.Err() == nil {
				s.restartLocked()
				s.mu.Unlock()
				continue
			}
		}
		yielded := ctx.Err() == nil && errors.Is(cause, errForeignVPN) &&
			(s.state.State == "connected" || s.state.State == "recovering" || recovering || !lastResume.IsZero())
		if stopErr == nil && yielded && s.resumeAfterVPN {
			s.state.Endpoint = ""
			s.state.YieldedToVPN = true
			s.transition("waiting-vpn", "")
			s.mu.Unlock()
			ready := waitForVPNResume(ctx, lastResume.Add(30*time.Second), p)
			s.mu.Lock()
			if ready && ctx.Err() == nil && s.resumeAfterVPN {
				lastResume = time.Now()
				s.restartLocked()
				s.mu.Unlock()
				continue
			}
		}
		s.attempt, s.stopErr = nil, stopErr
		if ctx.Err() == nil {
			_ = s.journal.Clear()
		}
		s.state.Endpoint = ""
		switch {
		case stopErr != nil:
			s.transition("error", stopErr.Error())
		case yielded && ctx.Err() == nil:
			s.state = core.Snapshot{Mode: "tun", YieldedToVPN: true}
			s.transition("disconnected", cause.Error())
		case ctx.Err() == nil && cause != nil:
			s.transition("error", cause.Error())
		default:
			s.state = core.Snapshot{Mode: "tun"}
			s.transition("disconnected", "")
		}
		s.mu.Unlock()
		return
	}
}

// restartLocked begins a fresh worker while preserving the active profile.
func (s *tunnelSession) restartLocked() {
	s.state = core.Snapshot{Mode: "tun", ProfileID: s.state.ProfileID, ProfileName: s.state.ProfileName}
	s.routing = nil
	s.transition("starting", "")
}

func waitForVPNResume(ctx context.Context, earliest time.Time, p profile.Profile) bool {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	readyChecks := 0
	for {
		select {
		case <-ctx.Done():
			return false
		case now := <-ticker.C:
			if now.Before(earliest) {
				continue
			}
			check, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, _, _, err := resolveUplink(check, p)
			cancel()
			if err != nil {
				readyChecks = 0
				continue
			}
			readyChecks++
			if readyChecks == 2 {
				return true
			}
		}
	}
}

func (s *tunnelSession) runOnce(ctx, startup context.Context, p profile.Profile, resumed <-chan struct{}, verifyInternet bool) (error, error) {
	var worker *xrayWorker
	var cause error
	start, cancel := context.WithTimeout(startup, sessionStartTimeout)
	defer cancel()
	peer, uplink, nativeIPv6, cause := resolveUplink(start, p)
	if cause == nil && start.Err() == nil {
		iface, err := net.InterfaceByIndex(int(uplink))
		if err != nil || iface.Name == adapterName {
			return errors.New("не удалось подтвердить физический интерфейс Xray"), nil
		}
		var reports *routingDiagnostics
		if p.Routes != nil {
			reports = &routingDiagnostics{}
			s.mu.Lock()
			s.routing = reports
			s.mu.Unlock()
		}
		worker, cause = startWorker(s.executable, workerRequest{Profile: p, Peer: peer, NativeIPv6: nativeIPv6, OutboundInterface: iface.Name}, reports)
	}
	if cause == nil && worker == nil {
		cause = start.Err()
	}
	captureIPv6 := tun.PlanIPv6(p, nativeIPv6, true).Capture
	var latency time.Duration
	if cause == nil {
		var startupProfile string
		if verifyInternet {
			startupProfile = p.Type
		}
		latency, cause = waitForTUN(start, worker.done, peer, uplink, captureIPv6, startupProfile)
	}
	cancel()
	if cause == nil {
		s.mu.Lock()
		if ctx.Err() == nil {
			s.state.ConnectedAt = time.Now()
			if verifyInternet {
				s.state.CheckedAt, s.state.Latency = s.state.ConnectedAt, latency
			}
			s.state.Endpoint = adapterName
			s.transition("connected", "")
		}
		s.mu.Unlock()
		cause = s.monitorTUN(ctx, worker.done, resumed, peer, uplink, captureIPv6, p.Type, !verifyInternet)
	}
	var stopErr error
	if worker != nil {
		stop, cancelStop := context.WithTimeout(context.Background(), sessionStopTimeout)
		stopErr = worker.shutdown(stop)
		cancelStop()
		// Keep ownership until the worker is gone, even if cleanup times out.
		<-worker.done
		if stopErr == nil {
			stopErr = verifyNetworkReleased()
		}
	}
	return cause, stopErr
}

func resolveUplink(ctx context.Context, p profile.Profile) (netip.Addr, uint32, bool, error) {
	if otherVPNSelected() {
		return netip.Addr{}, 0, false, errForeignVPN
	}
	if err := verifyNetworkReleased(); err != nil {
		return netip.Addr{}, 0, false, fmt.Errorf("%w: %v", errNetworkHeld, err)
	}
	var candidates []netip.Addr
	if p.Type == "vless" {
		if ip, err := netip.ParseAddr(p.VLESS.Address); err == nil {
			candidates = []netip.Addr{ip}
		} else {
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", p.VLESS.Address)
			if err != nil {
				var dnsErr *net.DNSError
				if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
					return netip.Addr{}, 0, false, errors.New("имя сервера VLESS не найдено")
				}
				return netip.Addr{}, 0, false, fmt.Errorf("%w: DNS не разрешил адрес сервера VLESS", tun.ErrTransient)
			}
			candidates = ips
		}
	} else {
		warp, err := p.XrayWARP()
		if err != nil {
			return netip.Addr{}, 0, false, err
		}
		candidates = []netip.Addr{warp.Remote.Addr()}
	}
	// Prefer IPv4 during bootstrap and retain support for IPv6-only peers.
	for _, useIPv6 := range []bool{false, true} {
		for _, candidate := range candidates {
			peer := candidate.Unmap()
			if ctx.Err() != nil || !peer.IsGlobalUnicast() || peer.Is6() != useIPv6 {
				continue
			}
			index, err := bestInterface(peer)
			if err != nil || index == 0 {
				continue
			}
			if foreign, valid := foreignInterface(index); !valid || foreign {
				continue
			}
			ipv6 := useIPv6 || publicIPv6OnUplink(index)
			if _, err := buildTUNConfig(p, peer, ipv6, ""); err != nil {
				return netip.Addr{}, 0, false, err
			}
			return peer, index, ipv6, nil
		}
	}
	return netip.Addr{}, 0, false, fmt.Errorf("%w: физический маршрут до сервера Xray недоступен", tun.ErrTransient)
}

func foreignInterface(index uint32) (foreign, valid bool) {
	row := win.MibIfRow2{InterfaceIndex: index}
	if err := win.GetIfEntry2Ex(win.MibIfEntryNormalWithoutStatistics, &row); err != nil || row.OperStatus != win.IfOperStatusUp {
		return false, false
	}
	if win.UTF16ToString(row.Alias[:]) == adapterName {
		return false, true
	}
	const ifTypePropVirtual = 53 // IANA ifType for WireGuard and Wintun adapters.
	// Do not mistake Windows' built-in 6to4, ISATAP and Teredo for a VPN.
	if row.TunnelType == 11 || row.TunnelType == 13 || row.TunnelType == 14 {
		return false, true
	}
	return row.TunnelType != 0 || row.Type == win.IF_TYPE_TUNNEL || row.Type == ifTypePropVirtual || row.Type == win.IF_TYPE_PPP, true
}

func otherVPNSelected() bool {
	for _, target := range publicTargets {
		if index, err := bestInterface(target); err == nil {
			if foreign, _ := foreignInterface(index); foreign {
				return true
			}
		}
	}
	// Our narrower Wintun prefixes can mask another VPN's default routes
	// when querying the best interface for a specific public address.
	return competingDefaultRoute()
}

func LoginNetwork() (ready, foreignVPN bool) {
	if otherVPNSelected() {
		return false, true
	}
	index, err := bestInterface(publicTargets[0])
	if err != nil {
		return false, false
	}
	foreign, valid := foreignInterface(index)
	return valid && !foreign, foreign
}

func waitForTUN(ctx context.Context, done <-chan struct{}, peer netip.Addr, uplink uint32, captureIPv6 bool, healthProfile string) (time.Duration, error) {
	check := time.NewTicker(150 * time.Millisecond)
	defer check.Stop()
	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if lastErr == nil {
				lastErr = errors.New("Windows не подтвердил готовность Wintun")
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				lastErr = startupTimeout{lastErr}
			}
			return 0, lastErr
		case <-done:
			return 0, errors.New("Xray завершился при запуске Wintun")
		case <-check.C:
		}
		if err := verifyTUNNetwork(peer, uplink, captureIPv6); err != nil {
			lastErr = err
			continue
		}
		if healthProfile == "" {
			return 0, nil
		}
		probe, cancel := context.WithTimeout(ctx, 7*time.Second)
		latency, err := tun.CheckProfileHTTPS(probe, healthProfile)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		if lastErr = verifyTUNNetwork(peer, uplink, captureIPv6); lastErr == nil {
			return latency, nil
		}
	}
}

func (s *tunnelSession) monitorTUN(ctx context.Context, done, resumed <-chan struct{}, peer netip.Addr, uplink uint32, captureIPv6 bool, profileKind string, checkStartup bool) error {
	// External DNS/HTTPS is diagnostic on startup. Wake recovery still checks
	// live traffic so a stale Wintun session can be rebuilt.
	var result <-chan tun.HTTPSResult
	if checkStartup {
		var finishHealth func()
		result, finishHealth = tun.CheckProfileHTTPSInBackground(ctx, profileKind)
		defer finishHealth()
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			select {
			case <-resumed:
				return fmt.Errorf("%w: Xray завершил сессию Wintun", errResumeRebuild)
			default:
				return fmt.Errorf("%w: Xray завершил сессию Wintun", tun.ErrTransient)
			}
		case checked := <-result:
			result = nil
			s.mu.Lock()
			if ctx.Err() == nil && s.state.State == "connected" && s.state.CheckedAt.IsZero() {
				if checked.Err != nil {
					s.recordEvent(checked.Err.Error(), "WARN")
				} else {
					s.state.Latency, s.state.CheckedAt = checked.Latency, time.Now()
				}
			}
			s.mu.Unlock()
		case <-resumed:
			if otherVPNSelected() {
				return errForeignVPN
			}
			check, cancel := context.WithTimeout(ctx, 10*time.Second)
			latency, err := waitForTUN(check, done, peer, uplink, captureIPv6, profileKind)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if otherVPNSelected() {
				return errForeignVPN
			}
			if err != nil {
				return fmt.Errorf("%w: %v", errResumeRebuild, err)
			}
			failures = 0
			s.mu.Lock()
			if ctx.Err() == nil && s.state.State == "recovering" {
				s.state.CheckedAt, s.state.Latency = time.Now(), latency
				s.transition("connected", "HTTPS проверен после сна Windows")
			}
			s.mu.Unlock()
		case <-tick.C:
			if otherVPNSelected() {
				return errForeignVPN
			}
			if err := verifyTUNNetwork(peer, uplink, captureIPv6); err != nil {
				failures++
				if failures == 3 {
					select {
					case <-resumed:
						return fmt.Errorf("%w: %v", errResumeRebuild, err)
					default:
						return fmt.Errorf("%w: %v", tun.ErrTransient, err)
					}
				}
			} else {
				failures = 0
			}
		}
	}
}
