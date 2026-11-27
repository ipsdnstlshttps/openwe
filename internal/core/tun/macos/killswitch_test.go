//go:build darwin

package macos

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReleaseOnlyUsesOwnedPFAnchorAndReference(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pf.json")
	if err := saveGuard(path, guardJournal{PID: os.Getpid(), BootID: dnsBootID(), Token: "42"}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "", nil
	}
	if err := releasePacketGuard(t.Context(), run, path); err != nil {
		t.Fatal(err)
	}
	want := []string{"-a " + guardAnchor + " -F rules", "-X 42"}
	if !slices.Equal(calls, want) {
		t.Fatalf("unexpected PF operations: %v", calls)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("recovery record remains after cleanup: %v", err)
	}
}

func TestGuardAcceptsMacOSDefaultScrubAnchor(t *testing.T) {
	if !validPFRoot("scrub-anchor \"com.apple/*\" all fragment reassemble\nanchor \"com.apple/*\" all\n") {
		t.Fatal("default macOS root rejected")
	}
}
