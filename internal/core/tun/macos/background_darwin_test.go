//go:build darwin

package macos

import (
	"context"
	"errors"
	"io"
	"net"
	"openwe/internal/core"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"openwe/internal/profile"
)

type backgroundFake struct {
	mu            sync.Mutex
	state         core.Snapshot
	starts, stops int
	ready         chan struct{}
	started       chan struct{}
	cleanup       chan struct{}
}

func (f *backgroundFake) Probe(context.Context) (core.Info, error) {
	return core.Info{Available: true, Compatible: true, Version: "26.11.9", XrayTUN: true}, nil
}
func (f *backgroundFake) Validate(context.Context, profile.Profile) error { return nil }
func (f *backgroundFake) Snapshot() core.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.state
	if s.State == "" {
		s.State = "disconnected"
	}
	s.Mode = "tun"
	return s
}
func (f *backgroundFake) Start(ctx context.Context, p profile.Profile) error {
	f.mu.Lock()
	f.starts++
	f.state.State = "starting"
	f.mu.Unlock()
	if f.started != nil {
		close(f.started)
	}
	if f.ready != nil {
		select {
		case <-f.ready:
		case <-ctx.Done():
			f.mu.Lock()
			f.state = core.Snapshot{State: "error", Error: "cancelled"}
			f.mu.Unlock()
			return ctx.Err()
		}
	}
	f.mu.Lock()
	f.state = core.Snapshot{State: "connected", Endpoint: "utun-test", ConnectedAt: time.Now()}
	f.mu.Unlock()
	return nil
}
func (f *backgroundFake) Stop(context.Context) error {
	f.mu.Lock()
	f.stops++
	f.state = core.Snapshot{State: "disconnected"}
	f.mu.Unlock()
	return nil
}
func (f *backgroundFake) ForceReleaseProtection(context.Context) error {
	if f.cleanup != nil {
		<-f.cleanup
	}
	return nil
}
func testBackgroundProfile(t *testing.T) profile.Profile {
	t.Helper()
	p, e := profile.Load("../../../profile/testdata/xray-warp.json")
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func testBackgroundClient(s *backgroundService) *ServiceTUN {
	return &ServiceTUN{rpc: func(ctx context.Context, r helperRequest) (helperReply, error) { return s.handle(r), nil }}
}
func waitBackground(t *testing.T, s *backgroundService, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.snapshot().State == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("state %s, want %s", s.snapshot().State, want)
}

func TestBackgroundSurvivesClientExitAndReattaches(t *testing.T) {
	backend := &backgroundFake{}
	owner := newBackgroundService(backend)
	p := testBackgroundProfile(t)
	first := testBackgroundClient(owner)
	if e := first.StartNamed(context.Background(), p, "Test profile"); e != nil {
		t.Fatal(e)
	}
	waitBackground(t, owner, "connected")
	first.Detach()
	second := testBackgroundClient(owner)
	if e := second.Refresh(context.Background()); e != nil {
		t.Fatal(e)
	}
	snap := second.Snapshot()
	if snap.State != "connected" || snap.ProfileName != "Test profile" || snap.ProfileID != core.ProfileID(p) || snap.ConnectedAt.IsZero() {
		t.Fatal("session identity lost", snap.State)
	}
	if len(second.BackgroundLogs()) == 0 {
		t.Fatal("service logs lost on reattach")
	}
	if e := second.Start(context.Background(), p); e == nil {
		t.Fatal("second tunnel accepted")
	}
	backend.mu.Lock()
	starts, stops := backend.starts, backend.stops
	backend.mu.Unlock()
	if starts != 1 || stops != 0 {
		t.Fatal("UI exit changed tunnel", starts, stops)
	}
	if e := second.Stop(context.Background()); e != nil {
		t.Fatal(e)
	}
	third := testBackgroundClient(owner)
	third.Refresh(context.Background())
	if third.Snapshot().State != "disconnected" || third.Snapshot().ProfileID != "" {
		t.Fatal("disconnect did not clear session")
	}
}
func TestBackgroundExitWhileConnectingDoesNotCancelOwner(t *testing.T) {
	f := &backgroundFake{ready: make(chan struct{}), started: make(chan struct{})}
	owner := newBackgroundService(f)
	ui := testBackgroundClient(owner)
	ctx, cancel := context.WithCancel(context.Background())
	if e := ui.StartNamed(ctx, testBackgroundProfile(t), "Pending"); e != nil {
		t.Fatal(e)
	}
	<-f.started
	cancel()
	ui.Detach()
	close(f.ready)
	waitBackground(t, owner, "connected")
	if e := owner.stop(); e != nil {
		t.Fatal(e)
	}
}
func TestBackgroundDisconnectCancelsPendingAndSerializesCleanup(t *testing.T) {
	f := &backgroundFake{ready: make(chan struct{}), started: make(chan struct{}), cleanup: make(chan struct{})}
	owner := newBackgroundService(f)
	p := testBackgroundProfile(t)
	owner.start(p, "Pending", false)
	<-f.started
	done := make(chan error, 1)
	go func() { done <- owner.stop() }()
	deadline := time.Now().Add(time.Second)
	for owner.snapshot().State != "stopping" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if e := owner.start(p, "Other", false); e == nil {
		t.Fatal("start during cleanup accepted")
	}
	close(f.cleanup)
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("pending start not cancelled")
	}
	waitBackground(t, owner, "disconnected")
}
func TestBackgroundRPCFailureDoesNotClaimDisconnectedOrStop(t *testing.T) {
	ui := &ServiceTUN{state: core.Snapshot{State: "connected", ProfileName: "Active"}, rpc: func(context.Context, helperRequest) (helperReply, error) {
		return helperReply{}, errors.New("unavailable")
	}}
	if ui.Refresh(context.Background()) == nil {
		t.Fatal("missing RPC error")
	}
	if ui.Snapshot().State != "error" {
		t.Fatal("RPC failure advertised as disconnected")
	}
}
func TestBackgroundRepliesContainNoProfileSecrets(t *testing.T) {
	f := &backgroundFake{}
	s := newBackgroundService(f)
	p := testBackgroundProfile(t)
	s.start(p, "Safe name", false)
	waitBackground(t, s, "connected")
	var out strings.Builder
	if e := writeHelperReply(&out, s.handle(helperRequest{Operation: "status"})); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(out.String(), "AQEBAQE") || strings.Contains(out.String(), "192.0.2.1") {
		t.Fatal("profile leaked into status")
	}
	if _, e := readHelperReply(strings.NewReader(out.String())); e != nil {
		t.Fatal(e)
	}
	s.stop()
}

type timeoutBackgroundFake struct {
	backgroundFake
	retrying chan struct{}
	resume   chan struct{}
}

func (f *timeoutBackgroundFake) Start(ctx context.Context, _ profile.Profile) error {
	f.mu.Lock()
	f.starts++
	attempt := f.starts
	f.state = core.Snapshot{State: "error", Error: "attempt timed out"}
	f.mu.Unlock()
	if attempt == 2 {
		close(f.retrying)
		select {
		case <-f.resume:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errXrayStartupTimeout
}

func TestBackgroundRetriesTimeoutWithoutPublishingIntermediateFailure(t *testing.T) {
	backend := &timeoutBackgroundFake{retrying: make(chan struct{}), resume: make(chan struct{})}
	owner := newBackgroundService(backend)
	if err := owner.start(testBackgroundProfile(t), "test", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-backend.retrying:
	case <-time.After(time.Second):
		t.Fatal("second attempt did not start")
	}
	snapshot := owner.snapshot()
	close(backend.resume)
	if snapshot.State != "starting" || snapshot.Error != "" {
		t.Fatalf("retry published an intermediate failure: %+v", snapshot)
	}
	waitBackground(t, owner, "recovering")
	if err := owner.stop(); err != nil {
		t.Fatal(err)
	}
	waitBackground(t, owner, "disconnected")
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.starts != 3 {
		t.Fatalf("attempts = %d, want 3", backend.starts)
	}
}

func TestReconnectPreflightsBeforeDisconnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.txt")
	p := testBackgroundProfile(t)
	var operations []string
	client := &ServiceTUN{
		Binary: "/usr/bin/true", RoutesPath: path,
		rpc: func(_ context.Context, req helperRequest) (helperReply, error) {
			operations = append(operations, req.Operation)
			reply := helperReply{Info: core.Info{XrayTUN: true}}
			if req.Operation == "status" {
				reply.Snapshot.State = "connected"
			}
			if req.Operation == "connect" && (req.Profile == nil || req.Profile.Routes == nil ||
				req.Profile.Routes.Text != "domain:example.org\n") {
				t.Fatal("reconnect did not use the validated rules")
			}
			return reply, nil
		},
	}
	if err := os.WriteFile(path, []byte("https://example.org\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := client.ReconnectNamed(context.Background(), p, "test"); err == nil ||
		!strings.Contains(err.Error(), "строка 1") || len(operations) != 0 {
		t.Fatalf("invalid rules reached helper: %v, %v", err, operations)
	}
	if err := os.WriteFile(path, []byte("domain:example.org\n"), 0600); err != nil {
		t.Fatal(err)
	}
	client.Binary = "/usr/bin/false"
	if err := client.ReconnectNamed(context.Background(), p, "test"); err == nil || len(operations) != 0 {
		t.Fatalf("rejected Xray config reached helper: %v, %v", err, operations)
	}
	client.Binary = "/usr/bin/true"
	if err := client.ReconnectNamed(context.Background(), p, "test"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(operations, ","); got != "status,disconnect,connect" {
		t.Fatalf("operations = %s", got)
	}
}

func TestBackgroundResumesOnlyAfterVPNAndRoutesAreClear(t *testing.T) {
	fake := &backgroundFake{state: core.Snapshot{State: "disconnected", YieldedToVPN: true}}
	owner := &backgroundService{adapter: fake, resumeAfterVPN: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner.resumeWatch = cancel
	p := testBackgroundProfile(t)
	ticks := make(chan time.Time)
	checked := make(chan struct{})
	finished := make(chan struct{})
	checks := 0
	go func() {
		defer close(finished)
		owner.awaitVPNResume(ctx, 0, p, "Previous profile", ticks, func(context.Context) bool {
			checks++
			checked <- struct{}{}
			return checks == 3
		})
	}()
	for range 2 {
		select {
		case ticks <- time.Now():
		case <-time.After(time.Second):
			t.Fatal("resume watcher stopped before route was available")
		}
		select {
		case <-checked:
		case <-time.After(time.Second):
			t.Fatal("resume watcher did not check availability")
		}
		if got := owner.snapshot().State; got != "waiting-vpn" {
			t.Fatalf("started before availability was confirmed: %s", got)
		}
	}
	select {
	case ticks <- time.Now():
	case <-time.After(time.Second):
		t.Fatal("resume watcher stopped")
	}
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatal("resume watcher did not check availability")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("resume did not finish")
	}
	waitBackground(t, owner, "connected")
	if got := owner.snapshot(); got.ProfileName != "Previous profile" || got.ProfileID != core.ProfileID(p) {
		t.Fatalf("resume did not reuse the previous profile: %+v", got)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.starts != 1 {
		t.Fatalf("starts = %d, want 1", fake.starts)
	}
}

func TestBackgroundCanCancelPendingVPNResume(t *testing.T) {
	for _, cancelBy := range []string{"disconnect", "setting"} {
		t.Run(cancelBy, func(t *testing.T) {
			fake := &backgroundFake{state: core.Snapshot{State: "disconnected", YieldedToVPN: true}}
			owner := &backgroundService{adapter: fake, resumeAfterVPN: true}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			owner.resumeWatch = cancel
			ticks := make(chan time.Time, 1)
			ticks <- time.Now()
			probing := make(chan struct{})
			finished := make(chan struct{})
			p := testBackgroundProfile(t)
			go func() {
				defer close(finished)
				owner.awaitVPNResume(ctx, 0, p, "Previous profile", ticks, func(probe context.Context) bool {
					close(probing)
					<-probe.Done()
					return true
				})
			}()
			select {
			case <-probing:
			case <-time.After(time.Second):
				t.Fatal("resume probe did not start")
			}
			if cancelBy == "disconnect" {
				if err := owner.stop(); err != nil {
					t.Fatal(err)
				}
			} else {
				owner.setResumeAfterVPN(false)
			}
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("resume was not canceled")
			}
			if got := owner.snapshot().State; got != "disconnected" {
				t.Fatalf("unexpected state after cancel: %s", got)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.starts != 0 || fake.stops != 0 {
				t.Fatalf("canceled wait changed network state: starts=%d stops=%d", fake.starts, fake.stops)
			}
		})
	}
}

type wakeTestTunnel struct {
	*TUN
	starts chan profile.Profile
}

func (f wakeTestTunnel) Start(_ context.Context, p profile.Profile) error {
	f.set(core.Snapshot{State: "connected", Endpoint: "utun-restored"})
	f.starts <- p
	return nil
}

func TestWakeRebuildWaitsForWorkerCleanup(t *testing.T) {
	for _, tc := range []string{"restart", "disconnect", "cleanup failed"} {
		t.Run(tc, func(t *testing.T) {
			conn, worker := net.Pipe()
			defer conn.Close()
			defer worker.Close()
			lifetime := make(chan struct{})
			tun := &TUN{conn: conn, done: lifetime, state: core.Snapshot{State: "connected", Endpoint: "utun-old"},
				releaseNetwork: func(context.Context) error { return nil }}
			adapter := wakeTestTunnel{TUN: tun, starts: make(chan profile.Profile, 1)}
			owner := &backgroundService{adapter: adapter, name: "Wake test"}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			owner.resumeWatch = cancel
			stopRead := make(chan struct{})
			allowCleanup := make(chan struct{})
			defer func() {
				select {
				case <-allowCleanup:
				default:
					close(allowCleanup)
				}
			}()
			go func() {
				buf := make([]byte, len("stop\n"))
				io.ReadFull(worker, buf)
				close(stopRead)
				<-allowCleanup
				tun.mu.Lock()
				tun.conn = nil
				tun.state = tun.stoppedState
				if tc == "cleanup failed" {
					tun.state = core.Snapshot{State: "error", Error: "worker не завершил очистку сети"}
				}
				tun.mu.Unlock()
				close(lifetime)
			}()
			stopped := make(chan struct{})
			monitorTicks := make(chan time.Time, 1)
			go func() {
				defer close(stopped)
				tun.runTUNMonitor(ctx, conn, monitorTicks, nil, time.Nanosecond, func(context.Context, bool) (time.Duration, error) {
					return 0, errors.New("не удалось проверить маршрут IPv4 через TUN")
				})
			}()
			monitorTicks <- time.Now()
			waitTUNState(t, tun, "recovering")
			monitorTicks <- time.Now()
			select {
			case <-stopRead:
			case <-ctx.Done():
				t.Fatal("worker was not stopped")
			}
			if got := owner.snapshot(); got.RebuildNetwork || got.State != "stopping" {
				t.Fatalf("rebuild published before cleanup: %+v", got)
			}
			close(allowCleanup)
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("worker cleanup did not finish")
			}
			p := testBackgroundProfile(t)
			switch tc {
			case "restart":
				if got := owner.snapshot().State; got != "recovering" {
					t.Fatalf("unexpected state after worker cleanup: %s", got)
				}
			case "disconnect":
				if err := owner.stop(); err != nil {
					t.Fatal(err)
				}
			case "cleanup failed":
				if got := owner.snapshot(); got.State != "error" || got.RebuildNetwork {
					t.Fatalf("cleanup failure allowed a restart: %+v", got)
				}
			}
			ticks := make(chan time.Time, 1)
			ticks <- time.Now()
			owner.awaitVPNResume(ctx, 0, p, "Wake test", ticks, func(context.Context) bool {
				t.Error("network rebuild consulted the foreign-VPN resume preference")
				return false
			})
			if tc == "restart" {
				select {
				case restarted := <-adapter.starts:
					if core.ProfileID(restarted) != core.ProfileID(p) || owner.snapshot().ProfileID != core.ProfileID(p) {
						t.Fatal("wake rebuild changed the selected profile")
					}
				case <-time.After(time.Second):
					t.Fatal("wake rebuild did not start")
				}
			} else if len(adapter.starts) != 0 {
				t.Fatal("cancelled or unclean recovery restarted the tunnel")
			}
		})
	}
}
