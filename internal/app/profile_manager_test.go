package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"openwe/internal/core"
	"openwe/internal/profile"
)

type switchingAdapter struct {
	profileAdapter
	attempts       []string
	failed         map[string]bool
	preflightError bool
}

func (a *switchingAdapter) TestProfile(context.Context, profile.Profile) (time.Duration, error) {
	if a.preflightError {
		return 0, errors.New("probe failed")
	}
	return time.Millisecond, nil
}

func (a *switchingAdapter) Stop(context.Context) error {
	a.attempts = append(a.attempts, "stop")
	a.state = core.Snapshot{State: "disconnected"}
	return nil
}

func (a *switchingAdapter) Start(_ context.Context, p profile.Profile) error {
	id := core.ProfileID(p)
	a.attempts = append(a.attempts, id)
	if a.failed[id] {
		a.state = core.Snapshot{State: "error", Error: "unavailable"}
		return errors.New("unavailable")
	}
	a.state = core.Snapshot{State: "connected", ProfileID: id}
	return nil
}

func profileFixture(t *testing.T, address string) profile.Entry {
	t.Helper()
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@" + address + ":443?type=tcp&security=tls#Fixture")
	if err != nil {
		t.Fatal(err)
	}
	return nodes[0].Entry
}

func profileController(t *testing.T) (*Controller, *switchingAdapter, string, string) {
	t.Helper()
	a := &switchingAdapter{profileAdapter: profileAdapter{state: core.Snapshot{State: "disconnected"}}, failed: map[string]bool{}}
	c := New(a, nil)
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := c.InitProfiles(path, true); err != nil {
		t.Fatal(err)
	}
	old, target := profileFixture(t, "first.example"), profileFixture(t, "second.example")
	if n, err := c.EditProfiles([]profile.Entry{old, target, old}); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	oldID, targetID := core.ProfileID(old.Profile), core.ProfileID(target.Profile)
	if _, err := c.SelectProfile(t.Context(), oldID); err != nil {
		t.Fatal(err)
	}
	a.state = core.Snapshot{State: "connected", ProfileID: oldID}
	return c, a, oldID, targetID
}

func TestSwitchProfileTransactions(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		failProbe, failNew, failOld bool
		wantNew, wantError          bool
	}{
		{name: "success", wantNew: true},
		{name: "preflight", failProbe: true, wantError: true},
		{name: "rollback", failNew: true, wantError: true},
		{name: "double failure", failNew: true, failOld: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, a, old, next := profileController(t)
			a.preflightError, a.failed[next], a.failed[old] = tc.failProbe, tc.failNew, tc.failOld
			_, err := c.SelectProfile(t.Context(), next)
			if (err != nil) != tc.wantError {
				t.Fatal(err)
			}
			selected := old
			if tc.wantNew {
				selected = next
			}
			index := slices.IndexFunc(c.ProfileRows(), func(row ProfileRow) bool { return row.Selected })
			if index < 0 || c.ProfileRows()[index].ID != selected {
				t.Fatal("selection committed incorrectly")
			}
			switch {
			case tc.failProbe:
				if len(a.attempts) != 0 || !c.ProfileRows()[1].Active {
					t.Fatal("preflight interrupted session")
				}
			case tc.failOld:
				if state, _ := c.ConnectionStatus(); state != "error" || !strings.Contains(err.Error(), "Не удалось восстановить предыдущее подключение.") {
					t.Fatal(state)
				}
			case tc.failNew:
				if !slices.Equal(a.attempts, []string{"stop", next, "stop", old}) || !c.ProfileRows()[1].Active || !strings.Contains(err.Error(), "Предыдущее подключение восстановлено.") {
					t.Fatal("previous profile not restored")
				}
			default:
				if !c.ProfileRows()[2].Active {
					t.Fatal("new connection was not confirmed")
				}
			}
		})
	}
}

func TestCatalogPreservesNamesAndCancelsOldResume(t *testing.T) {
	c, a, old, next := profileController(t)
	a.state.State = "waiting-vpn"
	rows := c.ProfileRows()
	if len(rows) != 3 || !rows[0].Builtin || !rows[1].Waiting || rows[1].Active {
		t.Fatal("incorrect waiting identity")
	}
	if err := c.RenameProfile(next, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SelectProfile(t.Context(), next); err != nil || !slices.Equal(a.attempts, []string{"stop"}) {
		t.Fatal("previous resume was not cancelled", err)
	}
	if err := c.DeleteProfile(next); err == nil {
		t.Fatal("selected profile was deleted")
	}
	if err := c.DeleteProfile(old); err != nil {
		t.Fatal(err)
	}
	reopened := New(a, nil)
	if err := reopened.InitProfiles(c.CatalogPath, true); err != nil {
		t.Fatal(err)
	}
	if got := reopened.ProfileRows(); len(got) != 2 || got[1].ID != next || got[1].Name != "Renamed" || !got[1].Selected {
		t.Fatal("profile identity or selection changed after reload")
	}
	if info, err := os.Stat(c.CatalogPath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal("profile file permissions", err)
	}
}

func TestProfilesRejectStaleWritesFromAnotherWindow(t *testing.T) {
	first, adapter, _, _ := profileController(t)
	second := New(adapter, nil)
	if err := second.InitProfiles(first.CatalogPath, true); err != nil {
		t.Fatal(err)
	}
	if _, err := first.EditProfiles([]profile.Entry{profileFixture(t, "third.example")}); err != nil {
		t.Fatal(err)
	}
	if _, err := second.EditProfiles([]profile.Entry{profileFixture(t, "fourth.example")}); !errors.Is(err, profile.ErrCatalogChanged) {
		t.Fatalf("stale write overwrote newer profiles: %v", err)
	}
	if err := second.InitProfiles(first.CatalogPath, true); err != nil {
		t.Fatal(err)
	}
	if len(second.ProfileRows()) != 4 {
		t.Fatal("updated catalog was lost")
	}
}

type systemSwitchAdapter struct {
	switchingAdapter
	full    bool
	observe func()
}

func (a *systemSwitchAdapter) SetFullWARP(full bool) { a.full = full }
func (a *systemSwitchAdapter) UsesFullWARP() bool    { return a.full }
func (a *systemSwitchAdapter) ReconnectWithRouting(ctx context.Context, p profile.Profile, _ string, full bool) error {
	if full != a.full {
		return errors.New("routing mode changed")
	}
	a.observe()
	if err := a.Stop(ctx); err != nil {
		return err
	}
	a.observe()
	return a.Start(ctx, p)
}

func TestSystemProfileSwitchDoesNotProbeThroughActiveWARP(t *testing.T) {
	warp, err := profile.Load("../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	adapter := &systemSwitchAdapter{full: true, switchingAdapter: switchingAdapter{
		preflightError: true,
		profileAdapter: profileAdapter{state: core.Snapshot{Mode: "tun", State: "connected", ProfileID: core.ProfileID(warp)}},
	}}
	c := New(adapter, &warp)
	if err := c.InitProfiles(filepath.Join(t.TempDir(), "profiles.json"), true); err != nil {
		t.Fatal(err)
	}
	target := profileFixture(t, "edge.example")
	if _, err := c.EditProfiles([]profile.Entry{target}); err != nil {
		t.Fatal(err)
	}
	next := core.ProfileID(target.Profile)
	var active []bool
	var states []string
	adapter.observe = func() {
		rows := c.ProfileRows()
		active = append(active, rows[0].Active)
		state, _ := c.ConnectionStatus()
		states = append(states, state)
	}
	if _, err := c.SelectProfile(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(active, []bool{true, false}) || !slices.Equal(states, []string{"connected", "connecting"}) ||
		!slices.Equal(adapter.attempts, []string{"stop", next}) ||
		!c.ProfileRows()[1].Active || !c.ProfileRows()[1].Selected {
		t.Fatalf("incorrect TUN switch from WARP: %v", adapter.attempts)
	}
}

func TestReopenedCatalogRecognizesGeneratedWARPFromLogin(t *testing.T) {
	p, err := profile.Load("../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, profile.GeneratedWARPFilename), cache, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profiles.json")
	adapter := &profileAdapter{state: core.Snapshot{
		Mode: "tun", State: "connected", ProfileID: core.ProfileID(p), Latency: time.Millisecond,
	}}

	// An already open UI may have saved a placeholder for the built-in entry
	// without the configuration generated in the background.
	catalog := profile.Catalog{Selected: 0, Entries: []profile.Entry{
		{ID: profile.BuiltinWARP, Name: "Встроенный"},
	}}
	if err := profile.SaveCatalog(path, &catalog); err != nil {
		t.Fatal(err)
	}
	controller := New(adapter, nil)
	if err := controller.InitProfiles(path, true); err != nil {
		t.Fatal(err)
	}
	rows := controller.ProfileRows()
	if len(rows) != 1 || !rows[0].Selected || !rows[0].Active || rows[0].Latency != time.Millisecond {
		t.Fatalf("connected profile was not restored in reopened UI: %+v", rows)
	}
	adapter.state.ProfileID = "different-active-session"
	if controller.ProfileRows()[0].Active {
		t.Fatal("selected WARP was marked as active for an unrelated service session")
	}
}
