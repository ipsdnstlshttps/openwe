package windows

import (
	"context"
	"errors"
	"time"
)

const (
	sessionStartAttempts = 3
	sessionStartTimeout  = 25 * time.Second
	sessionStartBudget   = 90 * time.Second
)

var errForeignVPN = errors.New("обнаружен другой активный VPN")

// startupTimeout preserves the startup phase in the journal. Other failures
// (including an unexpected worker exit) do not restart the tunnel.
type startupTimeout struct{ error }

func retryTunnelStart(ctx context.Context, delay time.Duration, run func(context.Context) (cause, stopErr error), retrying func(int, error)) (cause, stopErr error) {
	startup, cancel := context.WithTimeout(ctx, sessionStartBudget)
	defer cancel()
	for i := 1; ; i++ {
		if err := startup.Err(); err != nil {
			if cause == nil {
				cause = err
			}
			return cause, stopErr
		}
		cause, stopErr = run(startup)
		var timeout startupTimeout
		if i >= sessionStartAttempts || stopErr != nil || !errors.As(cause, &timeout) || startup.Err() != nil {
			return cause, stopErr
		}
		timer := time.NewTimer(delay)
		select {
		case <-startup.Done():
			timer.Stop()
			return cause, stopErr
		case <-timer.C:
			if startup.Err() == nil {
				retrying(i+1, cause)
			}
		}
	}
}

// waitForRecoveredUplink gives a waking physical network time to join Wi-Fi.
// Its caller has already stopped the old worker and verified route cleanup.
func waitForRecoveredUplink(ctx context.Context, delay time.Duration, probe func(context.Context) error) error {
	var lastErr error
	for ctx.Err() == nil {
		lastErr = probe(ctx)
		if lastErr == nil || errors.Is(lastErr, errForeignVPN) {
			return lastErr
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return ctx.Err()
}
