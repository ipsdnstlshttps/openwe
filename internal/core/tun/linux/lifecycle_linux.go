package linux

import (
	"context"
	"errors"
	"fmt"
	"time"

	"openwe/internal/core"
	"openwe/internal/core/tun"
)

const (
	startupBudget = 55 * time.Second
	// StartupWait includes the service's retries and final worker cleanup.
	StartupWait     = startupBudget + 10*time.Second
	startupAttempts = 3
	recoveryBudget  = 25 * time.Second
	resumeCooldown  = 30 * time.Second
)

var (
	errTUNStartupTimeout = errors.New("таймаут запуска Xray TUN")
	errNetworkHeld       = errors.New("интерфейс Openwe ещё не освобождён")
	errRebuildNetwork    = errors.New("сеть Linux не восстановилась")
)

// runUntilStopped owns one selected profile. An attempt returns only after its
// Xray process has stopped and the interface has been checked for cleanup.
func (s *session) runUntilStopped(ctx context.Context, attempt func(context.Context) (error, error), checkUplink func(context.Context) error, interval time.Duration) (error, error) {
	var lastResume time.Time
	var backoff tun.RecoveryDelay
	for ctx.Err() == nil {
		cause, cleanupErr := s.retryStart(ctx, attempt, interval)
		if cleanupErr != nil && ctx.Err() == nil {
			s.mu.Lock()
			active := s.recovering || !s.state.ConnectedAt.IsZero()
			if active {
				s.state.Endpoint = ""
				s.transition("recovering", cleanupErr.Error())
			}
			s.mu.Unlock()
			if active && tun.AwaitNetworkRelease(ctx, verifyNetworkReleased) && s.restart(ctx) {
				continue
			}
		}
		if cleanupErr != nil || ctx.Err() != nil {
			return cause, cleanupErr
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return ctx.Err(), nil
		}
		active := s.state.State == "connected" || !s.state.ConnectedAt.IsZero() || s.state.State == "recovering" || !lastResume.IsZero() || s.recovering
		connectedFor := time.Duration(0)
		if !s.state.ConnectedAt.IsZero() {
			connectedFor = time.Since(s.state.ConnectedAt)
		}
		retry := errors.Is(cause, errRebuildNetwork) || (!s.verifyInternet || active) &&
			(errors.Is(cause, errUplinkNotReady) || errors.Is(cause, errTUNStartupTimeout) || errors.Is(cause, tun.ErrTransient) || active && errors.Is(cause, errNetworkHeld))
		if retry {
			s.state.Endpoint = ""
			s.transition("recovering", cause.Error())
		}
		s.mu.Unlock()
		if errors.Is(cause, errRebuildNetwork) && cleanupErr == nil {
			check, cancel := context.WithTimeout(ctx, recoveryBudget)
			ready := waitForUplink(check, interval, time.Time{}, false, checkUplink)
			cancel()
			if ready == nil && s.restart(ctx) {
				continue
			}
			if errors.Is(ready, errForeignVPN) {
				cause, retry = ready, false
			}
		}
		if retry {
			if !tun.WaitRecovery(ctx, backoff.Next(connectedFor, interval)) || !s.restart(ctx) {
				return ctx.Err(), nil
			}
			continue
		}
		if !errors.Is(cause, errForeignVPN) || (!active && lastResume.IsZero()) {
			return cause, nil
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return nil, nil
		}
		s.state.Endpoint = ""
		s.state.YieldedToVPN = true
		resume := s.resumeAfterVPN
		if resume {
			s.transition("waiting-vpn", "")
		}
		s.mu.Unlock()
		if !resume || waitForUplink(ctx, interval, lastResume.Add(resumeCooldown), true, checkUplink) != nil {
			return cause, nil
		}
		if !s.restart(ctx) {
			return nil, nil
		}
		lastResume = time.Now()
	}
	return ctx.Err(), nil
}

func (s *session) restart(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	s.recovering = true
	s.state = core.Snapshot{Mode: "tun", ProfileID: s.state.ProfileID, ProfileName: s.state.ProfileName}
	s.transition("starting", s.state.ProfileName)
	return true
}

func (s *session) retryStart(ctx context.Context, attempt func(context.Context) (error, error), interval time.Duration) (cause, cleanupErr error) {
	startup, cancel := context.WithTimeout(ctx, startupBudget)
	defer cancel()
	timeouts := 0
	for startup.Err() == nil {
		cause, cleanupErr = attempt(startup)
		if cleanupErr != nil || startup.Err() != nil {
			break
		}
		switch {
		case errors.Is(cause, errTUNStartupTimeout):
			timeouts++
			if timeouts >= startupAttempts {
				return cause, nil
			}
			s.mu.Lock()
			if ctx.Err() == nil {
				s.addEvent("INFO", fmt.Sprintf("Повтор запуска Linux TUN %d/%d — %s", timeouts+1, startupAttempts, cause))
			}
			s.mu.Unlock()
		case errors.Is(cause, errUplinkNotReady):
			// Preparing a physical uplink does not consume a worker attempt.
		default:
			return cause, nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-startup.Done():
			timer.Stop()
			return cause, nil
		case <-timer.C:
		}
	}
	if cause == nil {
		cause = startup.Err()
	}
	return cause, cleanupErr
}

// Outside of a VPN yield, detect a competing VPN immediately. After yielding,
// require two consecutive working routes and respect the reconnect cooldown.
func waitForUplink(ctx context.Context, interval time.Duration, earliest time.Time, afterVPN bool, check func(context.Context) error) error {
	var lastErr error
	consecutive := 0
	for ctx.Err() == nil {
		if !time.Now().Before(earliest) {
			probe, cancel := context.WithTimeout(ctx, 5*time.Second)
			lastErr = check(probe)
			cancel()
			switch {
			case lastErr == nil:
				consecutive++
				if !afterVPN || consecutive == 2 {
					return nil
				}
			case !afterVPN && !errors.Is(lastErr, errUplinkNotReady):
				return lastErr
			default:
				consecutive = 0
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return errors.Join(ctx.Err(), lastErr)
}
