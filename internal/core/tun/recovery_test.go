package tun

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"openwe/internal/profile"
)

func TestRecoveryDelayAndCancellation(t *testing.T) {
	var retry RecoveryDelay
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		if got := retry.Next(0, time.Second); got != want*time.Second {
			t.Fatalf("delay = %v, want %vs", got, want)
		}
	}
	if retry.Next(time.Minute, time.Second) != time.Second {
		t.Fatal("stable session did not reset retry delay")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if WaitRecovery(ctx, time.Hour) {
		t.Fatal("cancelled retry proceeded")
	}
}

func TestRecoveryJournalIsBoundToBootAndOwner(t *testing.T) {
	p, err := profile.Load("../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	journal := IntentJournal{Path: filepath.Join(t.TempDir(), "intent.json"), Boot: "boot-1", Owner: "owner-1"}
	if err := journal.Save(Intent{Profile: p, Name: "Built-in", ResumeAfterVPN: true}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(journal.Path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("invalid journal: %v %v", info, err)
	}
	if intent, ok := journal.Load(); !ok || intent.Name != "Built-in" || !intent.ResumeAfterVPN {
		t.Fatal("missing saved intent")
	}
	for _, invalid := range []IntentJournal{
		{Path: journal.Path, Boot: "boot-2", Owner: journal.Owner},
		{Path: journal.Path, Boot: journal.Boot, Owner: "owner-2"},
	} {
		if _, ok := invalid.Load(); ok {
			t.Fatal("accepted intent from another boot or owner")
		}
	}
	if err := journal.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := journal.Load(); ok {
		t.Fatal("intent survived disconnect")
	}
}
