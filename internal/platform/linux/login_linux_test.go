package linux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxLoginRegistration(t *testing.T) {
	dir := t.TempDir()
	agent := loginAgent{
		unit: filepath.Join(dir, "system", loginUnitName),
		link: filepath.Join(dir, "user", "default.target.wants", loginUnitName),
	}
	ctx := t.Context()
	if state := agent.State(); !state.Available || state.Enabled {
		t.Fatalf("initial login state = %+v", state)
	}
	for range 2 {
		if err := agent.Set(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if state := agent.State(); !state.Available || !state.Enabled {
		t.Fatalf("enabled login state = %+v", state)
	}
	for range 2 {
		if err := agent.Set(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	if state := agent.State(); !state.Available || state.Enabled {
		t.Fatalf("disabled login state = %+v", state)
	}
	if _, err := os.Lstat(agent.link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("enablement link remained after disabling: %v", err)
	}
}

func TestLinuxLoginPreservesForeignRegistration(t *testing.T) {
	dir := t.TempDir()
	agent := loginAgent{
		unit: filepath.Join(dir, "openwe-login.service"),
		link: filepath.Join(dir, "default.target.wants.openwe-login.service"),
	}
	foreign := filepath.Join(dir, "foreign.service")
	if err := os.Symlink(foreign, agent.link); err != nil {
		t.Fatal(err)
	}
	if state := agent.State(); state.Available || state.Enabled {
		t.Fatalf("foreign registration treated as ours: %+v", state)
	}
	for _, enabled := range []bool{true, false} {
		if err := agent.Set(t.Context(), enabled); err == nil {
			t.Fatal("foreign registration accepted")
		}
	}
	if got, err := os.Readlink(agent.link); err != nil || got != foreign {
		t.Fatalf("foreign registration changed: %q, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := agent.Set(ctx, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled enable returned %v", err)
	}
}
