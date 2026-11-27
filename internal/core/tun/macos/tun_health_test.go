//go:build darwin

package macos

import (
	"context"
	"errors"
	"io"
	"net"
	"openwe/internal/core"
	"reflect"
	"testing"
	"time"
)

func TestTUNRoutesDetectPartialBypass(t *testing.T) {
	for _, bypass := range tunRouteTargets {
		err := checkTUNRoutes(context.Background(), "utun20", func(_ context.Context, target string) (string, error) {
			if target == bypass {
				return "en0", nil
			}
			return "utun20", nil
		})
		if err == nil {
			t.Fatalf("missed bypass for %s", bypass)
		}
	}
	if err := checkTUNRoutes(context.Background(), "utun20", func(context.Context, string) (string, error) { return "utun20", nil }); err != nil {
		t.Fatal(err)
	}
	if err := checkTUNRoutes(context.Background(), "utun20", func(context.Context, string) (string, error) { return "", errors.New("lookup failed") }); err == nil {
		t.Fatal("failed lookup accepted")
	}
}
func TestRouteArgumentsSelectIPv6OnDarwin(t *testing.T) {
	for _, tc := range []struct {
		target string
		want   []string
	}{
		{"1.1.1.1", []string{"-n", "get", "1.1.1.1"}},
		{"2606:4700:4700::1111", []string{"-n", "get", "-inet6", "2606:4700:4700::1111"}},
	} {
		if got := routeArguments(tc.target); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("route args: %v", got)
		}
	}
}

func TestTUNMonitorRecoversWithoutFailed(t *testing.T) {
	conn, worker := net.Pipe()
	defer conn.Close()
	defer worker.Close()
	tun := &TUN{conn: conn, state: core.Snapshot{State: "connected", Endpoint: "utun2048"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tun.runTUNMonitor(ctx, conn, ticks, nil, time.Second, func(_ context.Context, recovering bool) (time.Duration, error) {
			if !recovering {
				return 0, errors.New("temporary route failure")
			}
			return 87 * time.Millisecond, nil
		})
	}()
	ticks <- time.Now()
	waitTUNState(t, tun, "recovering")
	ticks <- time.Now()
	waitTUNState(t, tun, "connected")
	cancel()
	<-finished
	if got := tun.Snapshot(); got.Error != "" || got.Endpoint != "utun2048" || got.CheckedAt.IsZero() || got.Latency != 87*time.Millisecond {
		t.Fatalf("bad recovered snapshot: %+v", got)
	}
}

func TestTUNMonitorAllowsOneTrafficProbeFailure(t *testing.T) {
	conn, worker := net.Pipe()
	defer conn.Close()
	defer worker.Close()
	tun := &TUN{conn: conn, state: core.Snapshot{State: "connected", Endpoint: "utun2048"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ticks := make(chan time.Time)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		probes := 0
		tun.runTUNMonitor(ctx, conn, ticks, nil, time.Second, func(context.Context, bool) (time.Duration, error) {
			probes++
			if probes <= 2 {
				return 0, errTUNTraffic
			}
			return 35 * time.Millisecond, nil
		})
	}()
	ticks <- time.Now()
	deadline := time.Now().Add(time.Second)
	for tun.Snapshot().Progress == "" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := tun.Snapshot(); got.State != "connected" || !got.CheckedAt.IsZero() || got.Progress != errTUNTraffic.Error() {
		t.Fatalf("the first probe failure should only add a diagnostic: %+v", got)
	}
	ticks <- time.Now()
	waitTUNState(t, tun, "recovering")
	ticks <- time.Now()
	waitTUNState(t, tun, "connected")
	cancel()
	<-finished
	if got := tun.Snapshot(); got.CheckedAt.IsZero() || got.Latency != 35*time.Millisecond {
		t.Fatalf("missing background probe result: %+v", got)
	}
}

func TestTUNMonitorStopsWorkerBeforeFailed(t *testing.T) {
	conn, worker := net.Pipe()
	defer conn.Close()
	defer worker.Close()
	done := make(chan struct{})
	tun := &TUN{conn: conn, done: done, state: core.Snapshot{State: "connected", Endpoint: "utun2048"}}
	stopRead := make(chan string, 1)
	allowCleanup := make(chan struct{})
	go func() {
		line := make([]byte, len("stop\n"))
		io.ReadFull(worker, line)
		stopRead <- string(line)
		<-allowCleanup
		tun.mu.Lock()
		tun.conn = nil
		tun.state = core.Snapshot{State: "disconnected"}
		tun.mu.Unlock()
		close(done)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time)
	go tun.runTUNMonitor(ctx, conn, ticks, nil, time.Nanosecond, func(context.Context, bool) (time.Duration, error) {
		return 0, errDNSReplaced
	})
	ticks <- time.Now()
	waitTUNState(t, tun, "recovering")
	ticks <- time.Now()
	select {
	case line := <-stopRead:
		if line != "stop\n" || tun.Snapshot().State != "stopping" {
			t.Fatal("terminal failure reported before asking worker to stop")
		}
	case <-time.After(time.Second):
		t.Fatal("worker not asked to stop")
	}
	close(allowCleanup)
	waitTUNState(t, tun, "error")
	if got := tun.Snapshot(); got.Endpoint != "" || got.Error == "" {
		t.Fatalf("terminal failure retained an active endpoint or lost its reason: %+v", got)
	}
}

func waitTUNState(t *testing.T, tun *TUN, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if tun.Snapshot().State == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("waiting for %q, got %+v", want, tun.Snapshot())
}

func TestTUNMonitorStopsOnConflict(t *testing.T) {
	t.Run("foreign route", func(t *testing.T) {
		testTUNMonitorYields(t, func(ctx context.Context, _ bool) error {
			return checkTUNRoutes(ctx, "utun2048", func(_ context.Context, address string) (string, error) {
				if address == tunRouteTargets[0] {
					return "en0", nil
				}
				return "utun2049", nil
			})
		})
	})
}

func testTUNMonitorYields(t *testing.T, check func(context.Context, bool) error) {
	t.Helper()
	testTUNYield(t, func(ctx context.Context, tun *TUN, conn net.Conn, _ chan time.Time) {
		changes := make(chan struct{}, 1)
		changes <- struct{}{}
		tun.runTUNMonitor(ctx, conn, nil, changes, time.Minute, func(ctx context.Context, recovering bool) (time.Duration, error) {
			return 0, check(ctx, recovering)
		})
	})
}

func TestTUNMonitorStopsWhenAnotherVPNStartsConnecting(t *testing.T) {
	testTUNYield(t, func(ctx context.Context, tun *TUN, conn net.Conn, signal chan time.Time) {
		signal <- time.Now()
		tun.monitorCompetingVPN(ctx, conn, signal, func(context.Context) (bool, error) {
			return macOSVPNActive("* (Connecting) test VPN (test.bundle)"), nil
		})
	})
}

func testTUNYield(t *testing.T, run func(context.Context, *TUN, net.Conn, chan time.Time)) {
	t.Helper()
	conn, worker := net.Pipe()
	defer conn.Close()
	defer worker.Close()
	done := make(chan struct{})
	tun := &TUN{conn: conn, done: done, state: core.Snapshot{State: "connected", Endpoint: "utun2048"}}
	stopRead := make(chan string, 1)
	go func() {
		line := make([]byte, len("stop\n"))
		io.ReadFull(worker, line)
		stopRead <- string(line)
		tun.mu.Lock()
		tun.conn = nil
		tun.state = core.Snapshot{State: "disconnected"}
		tun.mu.Unlock()
		close(done)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	run(ctx, tun, conn, make(chan time.Time, 1))
	select {
	case got := <-stopRead:
		if got != "stop\n" {
			t.Fatalf("worker command = %q", got)
		}
	default:
		t.Fatal("worker was not stopped")
	}
	if snap := tun.Snapshot(); snap.State != "disconnected" || snap.Progress == "" || snap.Endpoint != "" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}
