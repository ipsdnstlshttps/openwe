//go:build darwin

package macos

import (
	"context"
	"errors"
	"openwe/internal/core"
	"openwe/internal/core/tun"
	"sync"
	"time"

	"openwe/internal/profile"
)

type backgroundService struct {
	events                             []core.ServiceEvent
	lastState, lastError, lastProgress string
	mu                                 sync.Mutex
	adapter                            core.Adapter
	name, id                           string
	busy, stopping                     bool
	cancel                             context.CancelFunc
	startDone                          chan struct{}
	info                               core.Info
	resumeAfterVPN                     bool
	resumeWatch                        context.CancelFunc
	resumeGeneration                   uint64
	lastAutoResume                     time.Time
	installHold                        time.Time
	journal                            tun.IntentJournal
	intent                             tun.Intent
	delay                              tun.RecoveryDelay
	retryAt                            time.Time
	retryStart, waitingRecovery        bool
	failFast                           bool
	recovering                         bool
	connectedSince                     time.Time
}

func newBackgroundService(a core.Adapter) *backgroundService {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, _ := a.Probe(ctx)
	return &backgroundService{adapter: a, info: info}
}
func (s *backgroundService) snapshotLocked() core.Snapshot {
	snap := s.adapter.Snapshot()
	if s.busy && !s.stopping {
		snap.State = "starting"
		snap.Error, snap.Progress = "", ""
	}
	if s.stopping {
		snap.State = "stopping"
	} else if !s.busy && s.resumeAfterVPN && s.resumeWatch != nil && s.waitingRecovery {
		snap.State, snap.Error = "waiting-vpn", ""
	} else if !s.busy && s.resumeWatch != nil && (snap.RebuildNetwork || s.retryStart) {
		snap.State = "recovering"
		snap.Error = ""
	} else if !s.busy && s.resumeAfterVPN && s.resumeWatch != nil && snap.State == "disconnected" && snap.YieldedToVPN {
		snap.State = "waiting-vpn"
	}
	if s.busy || s.stopping || snap.State == "connected" || snap.State == "waiting-vpn" || snap.State == "recovering" || snap.State == "error" || snap.Endpoint != "" {
		snap.ProfileName, snap.ProfileID = s.name, s.id
	}
	if snap.State != s.lastState || snap.Error != s.lastError || snap.Progress != s.lastProgress {
		message := snap.State
		if message == "waiting-vpn" {
			message = "waiting"
		}
		if snap.State == "error" {
			message = "failed — " + snap.Error
		} else if s.name != "" {
			message += " — " + s.name
		}
		if snap.Progress != "" {
			message += " — " + snap.Progress
		}
		if len(s.events) >= 100 {
			s.events = s.events[1:]
		}
		level := "INFO"
		switch snap.State {
		case "error":
			level = "ERR"
		case "connected":
			level = "OK"
		}
		s.events = append(s.events, core.ServiceEvent{Time: time.Now(), Message: message, Level: level})
		s.lastState, s.lastError, s.lastProgress = snap.State, snap.Error, snap.Progress
	}
	return snap
}
func (s *backgroundService) snapshot() core.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}
func (s *backgroundService) start(p profile.Profile, name string, resume bool) error {
	return s.connect(p, name, resume, false)
}

func (s *backgroundService) connect(p profile.Profile, name string, resume, failFast bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.snapshotLocked().State {
	case "waiting-vpn":
		return errors.New("сначала отмените ожидание другого VPN")
	case "recovering":
		return errors.New("дождитесь восстановления соединения или отключите туннель")
	}
	if time.Now().Before(s.installHold) {
		return errors.New("системный помощник обновляется")
	}
	s.delay, s.retryAt, s.retryStart, s.recovering, s.connectedSince = tun.RecoveryDelay{}, time.Time{}, false, false, time.Time{}
	s.failFast = failFast
	err := s.startLocked(p, name, resume)
	if err == nil {
		s.lastAutoResume = time.Time{}
	}
	return err
}
func (s *backgroundService) startLocked(p profile.Profile, name string, resume bool) error {
	snap := s.adapter.Snapshot()
	if s.busy || s.stopping || snap.State == "connected" || snap.Endpoint != "" {
		return errors.New("соединение уже существует; сначала /disconnect")
	}
	intent := tun.Intent{Profile: p, Name: name, ResumeAfterVPN: resume}
	if err := s.journal.Save(intent); err != nil {
		return errors.New("не удалось сохранить состояние подключения")
	}
	s.intent = intent
	s.cancelResumeLocked()
	s.retryStart, s.waitingRecovery = false, false
	s.resumeAfterVPN = resume
	s.name, s.id = name, core.ProfileID(p)
	s.busy = true
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	s.cancel = cancel
	done := make(chan struct{})
	s.startDone = done
	if s.info.XrayTUN {
		watch, stop := context.WithCancel(context.Background())
		s.resumeWatch = stop
		generation := s.resumeGeneration
		go s.watchVPNResume(watch, generation, p, name)
	}
	go func() {
		defer cancel()
		err := retryTunnelStart(ctx, time.Second, func(ctx context.Context) error { return s.adapter.Start(ctx, p) })
		s.mu.Lock()
		s.busy = false
		if err == nil {
			s.connectedSince = time.Now()
			s.failFast = false
		} else if !s.stopping {
			transient := errors.Is(err, errTransportNotReady) || errors.Is(err, errXrayStartupTimeout)
			if transient && !s.failFast {
				s.retryStart = true
			} else if s.recovering && errors.Is(err, errForeignVPNService) && s.resumeAfterVPN {
				s.waitingRecovery = true
			} else {
				_ = s.journal.Clear()
			}
		}
		s.snapshotLocked()
		s.cancel = nil
		close(done)
		s.mu.Unlock()
	}()
	return nil
}

// A missing uplink uses the overall deadline, without consuming a worker attempt.
func retryTunnelStart(ctx context.Context, uplinkInterval time.Duration, start func(context.Context) error) error {
	timeouts := 0
	var err error
	for ctx.Err() == nil {
		err = start(ctx)
		switch {
		case errors.Is(err, errXrayStartupTimeout):
			timeouts++
			if timeouts == 3 {
				return err
			}
		case errors.Is(err, errTransportNotReady):
			if !tun.WaitRecovery(ctx, uplinkInterval) {
				return err
			}
		default:
			return err
		}
	}
	return err
}

func (s *backgroundService) stop() error {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return errors.New("отключение уже выполняется")
	}
	waiting := s.snapshotLocked().State == "waiting-vpn"
	clearErr := s.journal.Clear()
	s.retryStart, s.waitingRecovery = false, false
	s.cancelResumeLocked()
	if waiting {
		s.name, s.id = "", ""
		s.mu.Unlock()
		return clearErr
	}
	s.stopping = true
	cancel, done := s.cancel, s.startDone
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.stopping = false; s.mu.Unlock() }()
	if cancel != nil {
		cancel()
	}
	ctx, stop := context.WithTimeout(context.Background(), 55*time.Second)
	defer stop()
	err := s.adapter.Stop(ctx)
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return errors.New("не завершено отключение фоновой сессии")
		}
	}
	if err == nil {
		err = s.adapter.Stop(ctx)
	}
	if r, ok := s.adapter.(interface{ ForceReleaseProtection(context.Context) error }); ok {
		if e := r.ForceReleaseProtection(ctx); e != nil {
			return e
		}
		// Successful privileged recovery is authoritative after a worker failure.
		err = nil
	}
	if err == nil {
		s.mu.Lock()
		s.name, s.id = "", ""
		s.mu.Unlock()
	}
	return errors.Join(err, clearErr)
}
