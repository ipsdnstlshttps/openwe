package windows

import (
	"context"
	"testing"
	"unsafe"

	"openwe/internal/core"
)

func TestIPForwardTableLayout(t *testing.T) {
	row := ipForwardRow{}
	table := ipForwardTable{}
	if unsafe.Sizeof(row) != 104 || unsafe.Offsetof(row.family) != 12 ||
		unsafe.Offsetof(row.prefixLength) != 40 || unsafe.Offsetof(table.first) != 8 {
		t.Fatal("invalid Windows IP route table layout")
	}
}

func TestCancelPendingVPNResume(t *testing.T) {
	for _, disable := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		attempt := &tunnelAttempt{cancel: cancel, done: make(chan struct{})}
		session := tunnelSession{
			attempt: attempt, resumeAfterVPN: true,
			state: core.Snapshot{Mode: "tun", State: "waiting-vpn"},
		}
		if disable {
			session.setResumePreference(false)
		} else if done := session.requestStop(); done != attempt.done {
			t.Fatal("disconnect did not retain ownership until cancellation completes")
		}
		if ctx.Err() != context.Canceled || session.state.State != "stopping" {
			t.Fatal("pending resume was not canceled")
		}
		cancel()
	}
}
