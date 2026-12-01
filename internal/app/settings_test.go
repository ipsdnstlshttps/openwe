package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"openwe/internal/core"
	"openwe/internal/profile"
)

func TestAutorunPersistsAndConnectsOnlyWhenEnabled(t *testing.T) {
	p, err := profile.Load("../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	first := New(&pendingAdapter{started: make(chan struct{})}, &p)
	if err = first.InitSettings(path); err != nil {
		t.Fatal(err)
	}
	if !first.autorun {
		t.Fatal("autoconnect must default on for a fresh install")
	}
	if !first.resumeAfterVPN || first.UsesFullWARP() {
		t.Fatal("fresh settings must resume after VPN and route by rules")
	}
	if err := first.SetPuffSetting(context.Background(), "auto", true); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("settings permissions")
	}
	adapter := &pendingAdapter{started: make(chan struct{})}
	second := New(adapter, &p)
	defer second.Close()
	if err = second.InitSettings(path); err != nil {
		t.Fatal(err)
	}
	second.StartAutorun(context.Background())
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("autorun did not start selected profile")
	}
	if err := second.SetPuffSetting(context.Background(), "auto", false); err != nil {
		t.Fatal(err)
	}
	if state, _ := second.ConnectionStatus(); state != "connecting" {
		t.Fatal("disabling autorun stopped current connection")
	}
	third := New(&pendingAdapter{started: make(chan struct{})}, &p)
	if err = third.InitSettings(path); err != nil || third.autorun {
		t.Fatal("off did not persist")
	}
}
func TestAutorunWithoutProfileDoesNotStartCore(t *testing.T) {
	adapter := &pendingAdapter{started: make(chan struct{})}
	c := New(adapter, nil)
	c.autorun = true
	c.StartAutorun(context.Background())
	select {
	case <-adapter.started:
		t.Fatal("autorun started without profile")
	default:
	}
}

func TestFirstTUNLaunchPreparesProfileAutomatically(t *testing.T) {
	adapter := &profileAdapter{state: core.Snapshot{Mode: "tun", State: "disconnected"}}
	c := New(adapter, nil)
	defer c.Close()
	if err := c.InitSettings(filepath.Join(t.TempDir(), "settings.json")); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	c.PrepareProfile = func(ctx context.Context) (profile.Profile, error) {
		close(started)
		<-ctx.Done()
		return profile.Profile{}, ctx.Err()
	}
	c.StartAutorun(context.Background())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first launch did not prepare WARP")
	}
	if state, _ := c.ConnectionStatus(); state != "preparing" {
		t.Fatalf("first launch state = %q", state)
	}
}

func TestAppearancePersistsAlongsideAutorun(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	first := New(nil, nil)
	if err := first.InitSettings(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(`{"autorun":false,"ui":{"theme":"light","noAnimation":true,"noPhrases":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := first.InitSettings(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := InitializeInstallSettings(filepath.Dir(settingsPath), true); err != nil {
		t.Fatal(err)
	}
	if first.autorun {
		t.Fatal("legacy explicit off was lost")
	}
	if err := first.SetPuffSetting(context.Background(), "auto", true); err != nil {
		t.Fatal(err)
	}
	second := New(nil, nil)
	if err := second.InitSettings(settingsPath); err != nil {
		t.Fatal(err)
	}
	theme, motion, phrases := second.UIOptions()
	if theme != "light" || motion || phrases || !second.autorun {
		t.Fatalf("restored settings = %q, %t, %t, autorun %t", theme, motion, phrases, second.autorun)
	}
}

type routingSettingsAdapter struct {
	core.Adapter
	full     bool
	state    string
	attempts []bool
	failNext bool
}

func (a *routingSettingsAdapter) ReconnectWithRouting(_ context.Context, _ profile.Profile, _ string, full bool) error {
	a.attempts = append(a.attempts, full)
	if a.failNext {
		a.failNext = false
		a.state = "error"
		return errors.New("test connection failed")
	}
	a.state = "connected"
	return nil
}

func (a *routingSettingsAdapter) UsesFullWARP() bool      { return a.full }
func (a *routingSettingsAdapter) SetFullWARP(full bool)   { a.full = full }
func (a *routingSettingsAdapter) Snapshot() core.Snapshot { return core.Snapshot{State: a.state} }

func TestRoutingModeDefaultsToRulesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"autorun":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &routingSettingsAdapter{full: true, state: "disconnected"}
	c := New(a, nil)
	if err := c.InitSettings(path); err != nil || a.full {
		t.Fatalf("expected rules by default, err=%v", err)
	}
	if err := c.SetPuffSetting(context.Background(), "route", true); err != nil || !a.full {
		t.Fatalf("expected full WARP, err=%v", err)
	}
	if err := c.SetPuffSetting(context.Background(), "motion", false); err != nil {
		t.Fatal(err)
	}
	a.full = false
	if err := c.InitSettings(path); err != nil || !a.full {
		t.Fatalf("full WARP did not persist, err=%v", err)
	}
	a.state = "connected"
	if err := c.SetPuffSetting(context.Background(), "route", false); err == nil || !a.full {
		t.Fatal("changed routing without the active profile")
	}
	a.state = "disconnected"
	if err := c.SetPuffSetting(context.Background(), "route", false); err != nil || a.full {
		t.Fatalf("expected rules after switching back, err=%v", err)
	}
}

func TestConnectedRoutingSwitchAndRollback(t *testing.T) {
	a := &routingSettingsAdapter{state: "connected"}
	p, err := profile.Load("../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	c := New(a, &p)
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := c.InitSettings(path); err != nil {
		t.Fatal(err)
	}
	if !c.PuffSettings().Routing.Available {
		t.Fatal("routing switch unavailable while connected")
	}
	if err := c.SetPuffSetting(context.Background(), "route", true); err != nil || !a.full {
		t.Fatalf("switch to full WARP: %v", err)
	}
	a.failNext = true
	if err := c.SetPuffSetting(context.Background(), "route", false); err == nil || !a.full || a.state != "connected" {
		t.Fatalf("previous connection was not restored: %v", err)
	}
	if !slices.Equal(a.attempts, []bool{true, false, true}) {
		t.Fatalf("unexpected reconnect sequence: %v", a.attempts)
	}
	if err := c.InitSettings(path); err != nil || !a.full {
		t.Fatalf("previous setting was not preserved: %v", err)
	}
}

type resumeSettingsAdapter struct {
	routingSettingsAdapter
	resume bool
}

func (a *resumeSettingsAdapter) SetResumePreference(enabled bool) { a.resume = enabled }

func (a *resumeSettingsAdapter) UpdateResumePreference(_ context.Context, enabled bool) error {
	a.SetResumePreference(enabled)
	return nil
}

func TestResumeVPNPreferencePersistsWithOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	ctx := context.Background()
	a := &resumeSettingsAdapter{routingSettingsAdapter: routingSettingsAdapter{state: "disconnected"}}
	c := New(a, nil)
	if err := c.InitSettings(path); err != nil {
		t.Fatal(err)
	}
	if option := c.PuffSettings().ResumeVPN; !option.Available || !option.Enabled || !a.resume {
		t.Fatalf("unexpected default: %+v", option)
	}
	if err := c.SetPuffSetting(ctx, "resume-vpn", true); err != nil || !a.resume {
		t.Fatalf("enable resume: %v", err)
	}
	if err := c.SetPuffSetting(ctx, "route", true); err != nil {
		t.Fatal(err)
	}
	b := &resumeSettingsAdapter{}
	reopened := New(b, nil)
	if err := reopened.InitSettings(path); err != nil || !b.resume || !b.full || !reopened.PuffSettings().ResumeVPN.Enabled {
		t.Fatalf("preferences were not restored: %v", err)
	}
	if err := reopened.SetPuffSetting(ctx, "resume-vpn", false); err != nil || b.resume {
		t.Fatalf("disable resume: %v", err)
	}
	preserved := &resumeSettingsAdapter{}
	if err := InitializeInstallSettings(filepath.Dir(path), true); err != nil {
		t.Fatal(err)
	}
	if err := New(preserved, nil).InitSettings(path); err != nil || preserved.resume || !preserved.full {
		t.Fatalf("reinstall changed saved preferences: %v", err)
	}
}

func TestDisableAutomaticUpdateCheckPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	c := New(&pendingAdapter{}, nil)
	if err := c.InitSettings(path); err != nil || !c.AutoUpdateCheckEnabled() {
		t.Fatalf("default update checking: %v", err)
	}
	if err := c.SetPuffSetting(t.Context(), "update-check", false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPuffSetting(t.Context(), "motion", false); err != nil {
		t.Fatal(err)
	}
	reopened := New(&pendingAdapter{}, nil)
	if err := reopened.InitSettings(path); err != nil || reopened.AutoUpdateCheckEnabled() {
		t.Fatalf("disabled update checking did not persist: %v", err)
	}
}
