package platform

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/profile"
)

type loginAdapter struct {
	core.Adapter
	state    string
	starts   int
	deferred bool
}

func (a *loginAdapter) Snapshot() core.Snapshot {
	return core.Snapshot{Mode: "tun", State: a.state, Error: "тестовый сбой туннеля"}
}

func (a *loginAdapter) Start(_ context.Context, _ profile.Profile) error {
	a.starts++
	a.state = "connected"
	if a.deferred {
		a.state = "starting"
	}
	return nil
}

func TestLoginAutoconnectCombinations(t *testing.T) {
	cfg, err := profile.Load("../../internal/profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, startup := range []bool{false, true} {
		for _, autoconnect := range []bool{false, true} {
			t.Run(fmt.Sprintf("startup=%t/autoconnect=%t", startup, autoconnect), func(t *testing.T) {
				ctx := context.Background()
				adapter := &loginAdapter{state: "disconnected"}
				controller := app.New(adapter, &cfg)
				if err := controller.InitSettings(filepath.Join(t.TempDir(), "settings.json")); err != nil {
					t.Fatal(err)
				}
				if err := controller.SetPuffSetting(ctx, "auto", autoconnect); err != nil {
					t.Fatal(err)
				}
				refreshes := 0
				refresh := func(context.Context) error { refreshes++; return nil }
				// launchd invokes this entry only when its independent job is registered.
				if startup {
					if err := RunAtLogin(ctx, controller, refresh, 95*time.Second, func(context.Context) (bool, error) { return false, nil }); err != nil {
						t.Fatal(err)
					}
				}
				want := 0
				if startup && autoconnect {
					want = 1
				}
				if adapter.starts != want || refreshes != want {
					t.Fatalf("starts=%d health checks=%d want=%d", adapter.starts, refreshes, want)
				}
				controller.StartAutorun(ctx)
				controller.WaitForAutoconnect()
				if autoconnect {
					want = 1
				}
				if adapter.starts != want {
					t.Fatalf("manual launch starts=%d want=%d", adapter.starts, want)
				}
			})
		}
	}
}

func TestLoginSkipsConnectionWhileAnotherVPNIsActive(t *testing.T) {
	ctx := context.Background()
	adapter := &loginAdapter{state: "disconnected"}
	controller := app.New(adapter, nil)
	if err := controller.InitSettings(filepath.Join(t.TempDir(), "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := controller.SetPuffSetting(ctx, "auto", true); err != nil {
		t.Fatal(err)
	}
	if err := RunAtLogin(ctx, controller, func(context.Context) error { return nil }, 95*time.Second, func(context.Context) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	if adapter.starts != 0 {
		t.Fatalf("started %d connections while another VPN was active", adapter.starts)
	}
}

func TestLoginWaitsForDaemonAfterBoot(t *testing.T) {
	attempts := 0
	err := waitForLoginHelper(context.Background(), func(context.Context) error {
		attempts++
		if attempts == 1 {
			return errors.New("socket is not ready")
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("attempts=%d error=%v", attempts, err)
	}
}

func TestLoginWaitsForActualTunnelResult(t *testing.T) {
	p, err := profile.Load("../../internal/profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"connected", "error"} {
		t.Run(result, func(t *testing.T) {
			ctx := context.Background()
			adapter := &loginAdapter{state: "disconnected", deferred: true}
			controller := app.New(adapter, &p)
			if err := controller.InitSettings(filepath.Join(t.TempDir(), "settings.json")); err != nil {
				t.Fatal(err)
			}
			checks := 0
			err := RunAtLogin(ctx, controller, func(context.Context) error {
				checks++
				if checks == 3 {
					adapter.state = result
				}
				return nil
			}, 95*time.Second, func(context.Context) (bool, error) { return false, nil })
			if checks != 3 || (err != nil) != (result == "error") {
				t.Fatalf("checks=%d result=%s error=%v", checks, result, err)
			}
		})
	}
}
