package app

import (
	"context"
	"openwe/internal/core/socks5"
	"openwe/internal/profile"
	"strings"
	"testing"
	"time"

	"openwe/internal/core"
)

func TestInputIsNotExecutedOrLogged(t *testing.T) {
	c := New(&socks5.Proxy{Binary: "/missing"}, nil)
	input := "/unknown hy2://MY_SECRET@example.com"
	c.Handle(context.Background(), input)
	c.Handle(context.Background(), "$(touch /tmp/should-never-be-executed)")
	logs, _ := c.Handle(context.Background(), "/logs")
	if strings.Contains(logs, "MY_SECRET") || strings.Contains(logs, "touch") {
		t.Fatal("user input was logged")
	}
	state, _ := c.ConnectionStatus()
	if state != "disconnected" {
		t.Fatal("unexpected connected state")
	}
	result, _ := c.Handle(context.Background(), "/connect")
	if !strings.Contains(result, "профиль не загружен") {
		t.Fatal("connection should be unavailable")
	}
}
func TestSessionEventsAreBounded(t *testing.T) {
	c := New(&socks5.Proxy{Binary: "/missing"}, nil)
	for i := 0; i < 150; i++ {
		c.record("event")
	}
	if len(c.events) != 100 {
		t.Fatal("unbounded event buffer")
	}
}

type pendingAdapter struct {
	started chan struct{}
}

func (a *pendingAdapter) Probe(context.Context) (core.Info, error)        { return core.Info{}, nil }
func (a *pendingAdapter) Validate(context.Context, profile.Profile) error { return nil }
func (a *pendingAdapter) Snapshot() core.Snapshot                         { return core.Snapshot{State: "disconnected"} }
func (a *pendingAdapter) Stop(context.Context) error                      { return nil }
func (a *pendingAdapter) Start(ctx context.Context, _ profile.Profile) error {
	close(a.started)
	<-ctx.Done()
	return ctx.Err()
}
func TestConnectingDoesNotBlockInputAndCanBeCancelled(t *testing.T) {
	p := profile.Profile{Type: "xray-warp"}
	adapter := &pendingAdapter{started: make(chan struct{})}
	c := New(adapter, &p)
	defer c.Close()
	output, _ := c.Handle(context.Background(), "/connect")
	state, _ := c.ConnectionStatus()
	if state != "connecting" {
		t.Fatal("accepted connection must be visible immediately")
	}
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	output, _ = c.Handle(context.Background(), "/connect")
	if output != "" {
		t.Fatal("duplicate connection should be ignored silently")
	}
	finished := make(chan struct{})
	go func() { c.Handle(context.Background(), "/disconnect"); close(finished) }()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not cancel connection")
	}
}

func TestFirstConnectPreparesProfileBeforeStartingAdapter(t *testing.T) {
	adapter := &pendingAdapter{started: make(chan struct{})}
	c := New(adapter, nil)
	defer c.Close()
	preparing, resume := make(chan struct{}), make(chan struct{})
	c.PrepareProfile = func(ctx context.Context) (profile.Profile, error) {
		close(preparing)
		select {
		case <-resume:
			return profile.Profile{Type: "xray-warp"}, nil
		case <-ctx.Done():
			return profile.Profile{}, ctx.Err()
		}
	}
	ctx := context.Background()
	if output, _ := c.Handle(ctx, "/connect"); output != "" {
		t.Fatal(output)
	}
	select {
	case <-preparing:
	case <-time.After(time.Second):
		t.Fatal("profile preparation did not start")
	}
	if state, _ := c.ConnectionStatus(); state != "preparing" {
		t.Fatal("profile preparation status missing")
	}
	select {
	case <-adapter.started:
		t.Fatal("adapter started before profile preparation completed")
	default:
	}
	c.Handle(ctx, "/connect")
	close(resume)
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("adapter did not start after profile preparation")
	}
}
