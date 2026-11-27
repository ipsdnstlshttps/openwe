package linux

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"openwe/internal/core"
	"openwe/internal/core/tun"
	"openwe/internal/profile"
)

func TestFailedStartRemainsVisible(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	s := session{state: core.Snapshot{Mode: "tun", State: "starting"}, cancel: cancel, done: done}
	s.run(ctx, profile.Profile{}, done, false)
	if s.state.State != "error" || s.state.Error == "" || s.done != nil {
		t.Fatalf("failed startup lost its error or remained active: %+v", s.state)
	}
	if len(s.events) != 1 || s.events[0].Level != "ERR" {
		t.Fatalf("startup failure was not recorded: %+v", s.events)
	}
	s.stop()
	if s.state.State != "disconnected" || s.state.Error != "" {
		t.Fatalf("disconnect did not clear the failure: %+v", s.state)
	}
}

func TestCanceledStartEndsDisconnected(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	s := session{state: core.Snapshot{Mode: "tun", State: "starting"}, cancel: cancel, done: done}
	if s.stop() != done {
		t.Fatal("stop must await startup cleanup")
	}
	s.run(ctx, profile.Profile{}, done, false)
	if s.state.State != "disconnected" || s.state.Error != "" {
		t.Fatalf("canceled startup ended with an unexpected state: %+v", s.state)
	}
	select {
	case <-done:
	default:
		t.Fatal("startup cleanup was not acknowledged")
	}
}

func TestHTTPSFailureOnlyAddsWarning(t *testing.T) {
	s := session{state: core.Snapshot{Mode: "tun", State: "connected"}}
	s.recordInternetCheck(t.Context(), tun.HTTPSResult{Err: context.DeadlineExceeded})
	if s.state.State != "connected" || s.state.Error != "" {
		t.Fatalf("a diagnostic changed the connection state: %+v", s.state)
	}
	if len(s.events) != 1 || s.events[0].Level != "WARN" {
		t.Fatalf("diagnostic warning missing: %+v", s.events)
	}
}

func TestLinuxSessionWaitsForVPNThenResumes(t *testing.T) {
	for _, test := range []struct {
		name string
		stop func(*session)
	}{
		{name: "automatic resume"},
		{name: "manual disconnect", stop: func(s *session) { s.stop() }},
		{name: "disable resume", stop: func(s *session) { s.setResumePreference(false) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			s := &session{
				state:  core.Snapshot{Mode: "tun", State: "connected", Endpoint: interfaceName, ProfileID: "profile"},
				cancel: cancel, done: done, resumeAfterVPN: true,
			}
			beforeResume := make(chan struct{})
			resumed := make(chan core.Snapshot, 1)
			var tries int
			var releaseVPN atomic.Bool
			go s.runSession(ctx, done, func(context.Context) (error, error) {
				tries++
				if tries == 1 {
					return errForeignVPN, nil
				}
				s.mu.Lock()
				resumed <- s.state
				s.mu.Unlock()
				<-ctx.Done()
				return nil, nil
			}, func(context.Context) error {
				select {
				case <-beforeResume:
				default:
					close(beforeResume)
				}
				if !releaseVPN.Load() {
					return errForeignVPN
				}
				return nil
			}, time.Millisecond)
			select {
			case <-beforeResume:
			case <-time.After(time.Second):
				t.Fatal("the session did not start waiting")
			}
			s.mu.Lock()
			state := s.state
			s.mu.Unlock()
			if state.State != "waiting-vpn" || state.Endpoint != "" || !state.YieldedToVPN {
				t.Fatalf("unexpected wait state: %+v", state)
			}
			if test.stop != nil {
				test.stop(s)
			}
			releaseVPN.Store(true)
			if test.stop == nil {
				select {
				case state := <-resumed:
					if state.State != "starting" || state.ProfileID != "profile" || state.YieldedToVPN {
						t.Fatalf("wrong state on resume: %+v", state)
					}
				case <-time.After(time.Second):
					t.Fatal("the session did not resume")
				}
				s.stop()
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("stopping did not cancel the session")
			}
			if s.state.State != "disconnected" || test.stop != nil && tries != 1 {
				t.Fatalf("stop left or restarted the session: %+v, %d attempts", s.state, tries)
			}
		})
	}
}

func TestLinuxSessionRetriesOnlyRecoverableFailures(t *testing.T) {
	cleanupErr := errors.New("cleanup failed")
	permanent := errors.New("bad config")
	for _, test := range []struct {
		name         string
		causes       []error
		cleanup      error
		wantAttempts int
	}{
		{name: "three worker timeouts", causes: []error{errUplinkNotReady, errTUNStartupTimeout, errTUNStartupTimeout, errTUNStartupTimeout}, wantAttempts: 4},
		{name: "permanent rejection", causes: []error{permanent}, wantAttempts: 1},
		{name: "failed cleanup", causes: []error{errTUNStartupTimeout}, cleanup: cleanupErr, wantAttempts: 1},
		{name: "foreign VPN", causes: []error{errForeignVPN}, wantAttempts: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &session{}
			attempts := 0
			cause, cleanup := s.retryStart(t.Context(), func(context.Context) (error, error) {
				attempts++
				if attempts > len(test.causes) {
					t.Fatal("unexpected retry")
				}
				return test.causes[attempts-1], test.cleanup
			}, time.Millisecond)
			if attempts != test.wantAttempts || cause != test.causes[attempts-1] || cleanup != test.cleanup {
				t.Fatalf("attempts=%d cause=%v cleanup=%v", attempts, cause, cleanup)
			}
		})
	}
}

func TestLinuxSessionRecoversNetworkWithTheSameProfile(t *testing.T) {
	s := &session{state: core.Snapshot{Mode: "tun", State: "connected", Endpoint: interfaceName, ProfileID: "profile"}}
	attempts := 0
	checks := 0
	cause, cleanup := s.runUntilStopped(t.Context(), func(context.Context) (error, error) {
		attempts++
		if attempts == 1 {
			return errRebuildNetwork, nil
		}
		if s.state.State != "starting" || s.state.ProfileID != "profile" || s.state.Endpoint != "" {
			t.Fatalf("wrong state when recreating TUN: %+v", s.state)
		}
		return nil, nil
	}, func(context.Context) error {
		checks++
		if s.state.State != "recovering" || s.state.Endpoint != "" {
			t.Fatalf("wrong state while checking uplink: %+v", s.state)
		}
		if checks == 1 {
			return errUplinkNotReady
		}
		return nil
	}, time.Millisecond)
	if cause != nil || cleanup != nil || attempts != 2 || checks != 2 {
		t.Fatalf("attempts=%d checks=%d cause=%v cleanup=%v", attempts, checks, cause, cleanup)
	}
}

func TestLinuxCleanupFailureStaysVisibleUntilReleased(t *testing.T) {
	stale := errors.New("Openwe TUN still exists")
	s := session{cleanupErr: stale, state: core.Snapshot{Mode: "tun", State: "error", Error: stale.Error()}}
	s.requestStop(func() error { return stale })
	if s.state.State != "error" || s.state.Error != stale.Error() || s.cleanupErr == nil {
		t.Fatalf("cleanup failure cleared early: %+v", s.state)
	}
	if err := s.setMaintenance(true); err == nil {
		t.Fatal("maintenance acquired with incomplete cleanup")
	}
	s.requestStop(func() error { return nil })
	if s.state.State != "disconnected" || s.cleanupErr != nil {
		t.Fatalf("successful cleanup was not acknowledged: %+v", s.state)
	}
	if err := s.setMaintenance(true); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxRecoveryContinuesAfterRetryBudgetAndStopsOnDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{state: core.Snapshot{Mode: "tun", State: "connected", ProfileID: "profile", ConnectedAt: time.Now()}}
	attempts := 0
	permanent := errors.New("invalid profile")
	cause, cleanup := s.runUntilStopped(ctx, func(context.Context) (error, error) {
		attempts++
		switch attempts {
		case 1:
			return errRebuildNetwork, nil
		case 2, 3, 4, 5, 6, 7, 8, 9, 10:
			return errTUNStartupTimeout, nil
		case 11:
			cancel()
			return nil, nil
		default:
			return permanent, nil
		}
	}, func(context.Context) error { return nil }, time.Microsecond)
	if cleanup != nil || !errors.Is(cause, context.Canceled) || attempts != 11 || s.state.ProfileID != "profile" {
		t.Fatalf("recovery: attempts=%d state=%+v cause=%v cleanup=%v", attempts, s.state, cause, cleanup)
	}
}
