package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"openwe/internal/app"
	"openwe/internal/core/tun/windows"
	"openwe/internal/platform"
	"openwe/internal/profile"
)

const (
	runKey              = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	preferenceKey       = `SOFTWARE\Openwe`
	startupValue        = "Openwe"
	startupRestoreValue = "StartupRestoreAfterUninstall"
)

type windowsLoginAgent struct {
	command string
	legacy  []string
}

func (a *windowsLoginAgent) owns(value string) bool {
	return strings.EqualFold(value, a.command) || slices.ContainsFunc(a.legacy, func(old string) bool {
		return strings.EqualFold(value, old)
	})
}

func LoginAgent() app.LoginStartup {
	if !windows.ServiceInstalled() {
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return nil
	}
	system, err := win.GetSystemDirectory()
	if err != nil {
		return nil
	}
	powershell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	program := filepath.Join(filepath.Dir(executable), "openwe.exe")
	return &windowsLoginAgent{
		command: fmt.Sprintf(`"%s"`, filepath.Join(filepath.Dir(executable), "login", "Openwe.exe")),
		legacy: []string{
			fmt.Sprintf("\"%s\"", filepath.Join(filepath.Dir(executable), "openwe-login.exe")),
			fmt.Sprintf(`"%s" -NoP -NonI -W Hidden -C "& '%s' --login-startup"`, powershell, strings.ReplaceAll(program, "'", "''")),
		},
	}
}

func (a *windowsLoginAgent) State() app.ToggleState {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return app.ToggleState{Available: true}
	}
	if err != nil {
		return app.ToggleState{}
	}
	defer key.Close()
	value, _, err := key.GetStringValue(startupValue)
	if errors.Is(err, registry.ErrNotExist) {
		return app.ToggleState{Available: true}
	}
	owned := err == nil && a.owns(value)
	return app.ToggleState{Available: owned, Enabled: owned}
}

func (a *windowsLoginAgent) Set(ctx context.Context, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return errors.New("не удалось открыть настройки автозапуска Windows")
	}
	defer key.Close()
	previous, _, err := key.GetStringValue(startupValue)
	if !errors.Is(err, registry.ErrNotExist) && (err != nil || !a.owns(previous)) {
		return errors.New("имя Openwe уже занято в настройках автозапуска")
	}
	existed := err == nil
	prefs, _, err := registry.CreateKey(registry.CURRENT_USER, preferenceKey, registry.SET_VALUE)
	if err != nil {
		return errors.New("не удалось открыть настройки Openwe")
	}
	defer prefs.Close()
	if enabled {
		err = key.SetStringValue(startupValue, a.command)
	} else if existed {
		err = key.DeleteValue(startupValue)
	}
	if err != nil {
		return errors.New("не удалось изменить автозапуск Windows")
	}
	if err := prefs.SetDWordValue("StartupConfigured", 1); err != nil {
		if existed {
			_ = key.SetStringValue(startupValue, previous)
		} else if enabled {
			_ = key.DeleteValue(startupValue)
		}
		return errors.New("не удалось сохранить настройку автозапуска")
	}
	_ = prefs.DeleteValue(startupRestoreValue)
	return nil
}

func configureWindowsInstall() error {
	if err := windows.CheckInstalledService(); err != nil {
		return err
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := app.InitializeInstallSettings(directory, true); err != nil {
		return err
	}
	if err := profile.RefreshStandardRoutes(filepath.Join(directory, "routes.txt")); err != nil {
		return err
	}
	agent, _ := LoginAgent().(*windowsLoginAgent)
	if agent == nil {
		return errors.New("автозапуск Windows недоступен")
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, preferenceKey, registry.QUERY_VALUE)
	if err == nil {
		configured, _, readErr := key.GetIntegerValue("StartupConfigured")
		restore, _, _ := key.GetIntegerValue(startupRestoreValue)
		key.Close()
		if readErr == nil && configured != 0 {
			if state := agent.State(); state.Enabled || state.Available && restore != 0 {
				return agent.Set(context.Background(), true)
			}
			return nil
		}
		if readErr != nil && !errors.Is(readErr, registry.ErrNotExist) {
			return errors.New("не удалось прочитать настройку автозапуска")
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return errors.New("не удалось прочитать настройки Openwe")
	}
	return agent.Set(context.Background(), true)
}

func RunLogin(ctx context.Context, controller *app.Controller, refresh func(context.Context) error) error {
	return platform.RunAtLogin(ctx, controller, refresh, windows.StartupWait, func(ctx context.Context) (bool, error) {
		var active bool
		err := platform.WaitAtLogin(ctx, 30*time.Second, func(context.Context) (bool, error) {
			ready, foreignVPN := windows.LoginNetwork()
			active = foreignVPN
			return ready || active, nil
		})
		return active, err
	})
}
