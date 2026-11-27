package app

import (
	"context"
	"errors"
	"testing"

	"openwe/internal/core"
	"openwe/internal/profile"
)

type detachedAdapter struct {
	profileAdapter
	stops    int
	detached bool
}

func (a *detachedAdapter) Stop(context.Context) error { a.stops++; return nil }
func (a *detachedAdapter) Detach()                    { a.detached = true }
func TestCloseDetachesBackgroundWithoutDisconnect(t *testing.T) {
	a := &detachedAdapter{profileAdapter: profileAdapter{state: core.Snapshot{Mode: "tun", State: "connected", ProfileName: "Background"}}}
	c := New(a, nil)
	c.Close()
	if !a.detached || a.stops != 0 {
		t.Fatal("UI close stopped background service")
	}
	if c.SelectedProfileName() != "Background" {
		t.Fatal("active service identity not shown")
	}
}
func TestAutorunDoesNotStartOverExistingBackgroundSession(t *testing.T) {
	a := &detachedAdapter{profileAdapter: profileAdapter{state: core.Snapshot{Mode: "tun", State: "starting", ProfileName: "Background"}}}
	c := New(a, nil)
	c.autorun = true
	c.StartAutorun(context.Background())
	if c.busy {
		t.Fatal("autorun started duplicate session")
	}
	c.Close()
}

func TestReopenConnectedAdoptsWithoutRegistering(t *testing.T) {
	a := &detachedAdapter{profileAdapter: profileAdapter{state: core.Snapshot{
		Mode: "tun", State: "connected", ProfileName: "Background",
	}}}
	c := New(a, nil)
	c.autorun = true
	prepared := make(chan struct{}, 1)
	c.PrepareProfile = func(context.Context) (profile.Profile, error) {
		prepared <- struct{}{}
		return profile.Profile{}, errors.New("reopen should reuse the active session")
	}
	c.StartAutorun(context.Background())
	state, _ := c.ConnectionStatus()
	c.Close()
	if state != "connected" || len(prepared) != 0 || a.stops != 0 || !a.detached {
		t.Fatalf("reopening did not preserve the live session: state %q, prepared %d, stops %d", state, len(prepared), a.stops)
	}
}
