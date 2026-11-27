package windows

import (
	"context"
	"testing"

	"openwe/internal/core"
)

func TestPowerResumeOnlyRechecksAnActiveTunnel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempt := &tunnelAttempt{cancel: cancel, done: make(chan struct{}), resumed: make(chan struct{}, 1)}
	session := &tunnelSession{attempt: attempt, state: core.Snapshot{State: "connected", ProfileName: "test"}}

	session.networkResumed()
	session.networkResumed()
	if state, events := session.snapshot(); state.State != "recovering" || state.Error != "" ||
		len(attempt.resumed) != 1 || len(events) != 1 {
		t.Fatalf("wake must enqueue a single recheck: %+v, events=%d", state, len(events))
	}
	<-attempt.resumed
	if done := session.requestStop(); done != attempt.done || ctx.Err() == nil {
		t.Fatal("manual disconnect did not cancel recovery")
	}
	session.networkResumed()
	if state, _ := session.snapshot(); state.State != "stopping" || len(attempt.resumed) != 0 {
		t.Fatalf("wake tried to interrupt manual disconnect: %+v", state)
	}
}
