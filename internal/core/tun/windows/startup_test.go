package windows

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRetryTunnelStart(t *testing.T) {
	dns := errors.New("HTTPS по IPv4: таймаут на этапе DNS")
	timeout := startupTimeout{dns}
	cleanup := errors.New("Windows did not release Wintun")
	foreign := errors.New("another VPN is active")
	type result struct{ cause, stopErr error }
	for _, tc := range []struct {
		name    string
		results []result
		retries []int
	}{
		{"recovers", []result{{timeout, nil}, {nil, nil}}, []int{2}},
		{"exhausts attempts", []result{{timeout, nil}, {timeout, nil}, {timeout, nil}}, []int{2, 3}},
		{"cleanup failure", []result{{timeout, cleanup}}, nil},
		{"other VPN", []result{{foreign, nil}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starts := 0
			var retries []int
			cause, stopErr := retryTunnelStart(t.Context(), 0, func(ctx context.Context) (error, error) {
				if starts >= len(tc.results) {
					t.Fatal("unexpected new worker")
				}
				result := tc.results[starts]
				starts++
				return result.cause, result.stopErr
			}, func(next int, lastError error) {
				retries = append(retries, next)
				if lastError.Error() != dns.Error() {
					t.Fatalf("lost cause of the retry: %v", lastError)
				}
			})
			want := tc.results[len(tc.results)-1]
			if starts != len(tc.results) || !slices.Equal(retries, tc.retries) || cause != want.cause || stopErr != want.stopErr {
				t.Fatalf("starts=%d retries=%v cause=%v cleanup=%v", starts, retries, cause, stopErr)
			}
		})
	}
}

func TestRetryTunnelStartCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	starts := 0
	timeout := startupTimeout{errors.New("timed out")}
	_, _ = retryTunnelStart(ctx, time.Hour, func(context.Context) (error, error) {
		if starts != 0 {
			t.Fatal("started again after cancellation")
		}
		starts++
		cancel()
		return timeout, nil
	}, func(int, error) {
		t.Fatal("scheduled a retry after cancellation")
	})
	if starts != 1 {
		t.Fatalf("starts = %d", starts)
	}
}

func TestRetryTunnelStartCanceledBeforeNextWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	starts := 0
	timeout := startupTimeout{errors.New("timed out")}
	_, _ = retryTunnelStart(ctx, 0, func(context.Context) (error, error) {
		starts++
		return timeout, nil
	}, func(int, error) {
		cancel()
	})
	if starts != 1 {
		t.Fatalf("started after cancellation: %d", starts)
	}
}

func TestWaitForRecoveredUplink(t *testing.T) {
	offline := errors.New("physical route not ready")
	t.Run("retries temporary route loss", func(t *testing.T) {
		checks := 0
		err := waitForRecoveredUplink(t.Context(), 0, func(context.Context) error {
			checks++
			if checks < 3 {
				return offline
			}
			return nil
		})
		if err != nil || checks != 3 {
			t.Fatalf("checks=%d, error=%v", checks, err)
		}
	})
	t.Run("yields to another VPN", func(t *testing.T) {
		err := waitForRecoveredUplink(t.Context(), 0, func(context.Context) error {
			return errForeignVPN
		})
		if !errors.Is(err, errForeignVPN) {
			t.Fatal(err)
		}
	})
	t.Run("manual stop cancels wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		checks := 0
		_ = waitForRecoveredUplink(ctx, time.Hour, func(context.Context) error {
			checks++
			cancel()
			return offline
		})
		if checks != 1 {
			t.Fatalf("unexpected checks after cancellation: %d", checks)
		}
	})
}
