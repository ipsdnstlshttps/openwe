//go:build darwin

package macos

import (
	"context"
	"errors"
	"net"
	"time"

	"openwe/internal/profile"
)

func (s *backgroundService) cancelResumeLocked() {
	s.resumeGeneration++
	if s.resumeWatch != nil {
		s.resumeWatch()
		s.resumeWatch = nil
	}
}

func (s *backgroundService) setResumeAfterVPN(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resumeWatch != nil && !s.stopping {
		intent := s.intent
		intent.ResumeAfterVPN = enabled
		var err error
		if !enabled && (s.adapter.Snapshot().YieldedToVPN || s.waitingRecovery) {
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
	if !enabled && !s.busy && (s.adapter.Snapshot().YieldedToVPN || s.waitingRecovery) {
		s.cancelResumeLocked()
	}
	return nil
}

func vpnResumeReady(ctx context.Context, p profile.Profile) bool {
	active, err := MacOSVPNActive(ctx)
	if err != nil || active {
		return false
	}
	iface, err := xrayPhysicalInterface(ctx, p, lookupRoute)
	if err != nil {
		return false
	}
	uplink, err := net.InterfaceByName(iface)
	return err == nil && uplink.Flags&net.FlagUp != 0 && uplink.Flags&net.FlagLoopback == 0
}

func (s *backgroundService) watchVPNResume(ctx context.Context, generation uint64, p profile.Profile, name string) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	s.awaitVPNResume(ctx, generation, p, name, tick.C, func(ctx context.Context) bool { return vpnResumeReady(ctx, p) })
}

func (s *backgroundService) awaitVPNResume(ctx context.Context, generation uint64, p profile.Profile, name string, ticks <-chan time.Time, ready func(context.Context) bool) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.resumeGeneration == generation {
			s.cancelResumeLocked()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		s.mu.Lock()
		snap := s.snapshotLocked()
		stale := s.resumeGeneration != generation || s.stopping
		cooldown := time.Since(s.lastAutoResume) < 30*time.Second
		if !stale && !s.busy && (snap.RebuildNetwork || s.retryStart) && ctx.Err() == nil {
			if s.retryAt.IsZero() {
				connectedFor := time.Duration(0)
				if !s.connectedSince.IsZero() {
					connectedFor = time.Since(s.connectedSince)
					s.connectedSince = time.Time{}
				}
				delay := s.delay.Next(connectedFor, time.Second)
				s.retryAt = time.Now().Add(delay)
				// A worker that completed an ordinary network handoff is already clean.
				if snap.RebuildNetwork && s.adapter.Snapshot().Error == "" {
					s.retryAt = time.Now()
				}
			}
			if time.Now().Before(s.retryAt) {
				s.mu.Unlock()
				continue
			}
			s.retryStart, s.recovering = true, true
			s.mu.Unlock()
			cleanup, cancel := context.WithTimeout(ctx, 5*time.Second)
			var err error
			if release, ok := s.adapter.(interface{ ForceReleaseProtection(context.Context) error }); ok && (snap.RebuildNetwork || snap.State == "recovering") {
				err = release.ForceReleaseProtection(cleanup)
			}
			cancel()
			s.mu.Lock()
			if s.resumeGeneration != generation || s.stopping || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			s.retryAt = time.Time{}
			if err == nil && s.startLocked(p, name, s.resumeAfterVPN) == nil {
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Unlock()
		if stale {
			return
		}
		if snap.State == "error" || snap.State == "disconnected" {
			s.mu.Lock()
			if s.resumeGeneration == generation && !s.busy {
				_ = s.journal.Clear()
			}
			s.mu.Unlock()
			return
		}
		if snap.State != "waiting-vpn" || cooldown {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		canResume := ready(probe)
		cancel()
		if !canResume {
			continue
		}
		s.mu.Lock()
		if ctx.Err() == nil && s.resumeGeneration == generation && s.snapshotLocked().State == "waiting-vpn" {
			if s.startLocked(p, name, true) == nil {
				s.lastAutoResume = time.Now()
			}
		}
		s.mu.Unlock()
		return
	}
}
