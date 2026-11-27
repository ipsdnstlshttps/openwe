package linux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"openwe/internal/app"
	linuxTUN "openwe/internal/core/tun/linux"
	"openwe/internal/platform"
)

const (
	loginUnitName = "openwe-login.service"
	loginUnitPath = "/etc/systemd/user/" + loginUnitName
)

type loginAgent struct {
	unit string
	link string
}

func installedLoginUnit() bool {
	info, err := os.Lstat(loginUnitPath)
	return err == nil && info.Mode().IsRegular()
}

func loginAgentForUser() (*loginAgent, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, errors.New("не найдена папка настроек автозапуска")
	}
	return &loginAgent{
		unit: loginUnitPath,
		link: filepath.Join(config, "systemd", "user", "default.target.wants", loginUnitName),
	}, nil
}

func LoginAgent() app.LoginStartup {
	if !installedLoginUnit() {
		return nil
	}
	agent, err := loginAgentForUser()
	if err != nil {
		return nil
	}
	return agent
}

func (a *loginAgent) linkEnabled() (bool, error) {
	target, err := os.Readlink(a.link)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || target != a.unit {
		return false, errors.New("имя Openwe уже занято в настройках автозапуска")
	}
	return true, nil
}

func (a *loginAgent) State() app.ToggleState {
	enabled, err := a.linkEnabled()
	if err != nil {
		return app.ToggleState{Detail: err.Error()}
	}
	return app.ToggleState{Enabled: enabled, Available: true}
}

func (a *loginAgent) Set(ctx context.Context, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := a.linkEnabled()
	if err != nil || current == enabled {
		return err
	}
	if !enabled {
		if err := os.Remove(a.link); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("не удалось отключить автозапуск: %w", err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.link), 0700); err != nil {
		return fmt.Errorf("не удалось создать папку автозапуска: %w", err)
	}
	if err := os.Symlink(a.unit, a.link); err != nil {
		if errors.Is(err, os.ErrExist) {
			if existing, checkErr := a.linkEnabled(); existing || checkErr != nil {
				return checkErr
			}
		}
		return fmt.Errorf("не удалось включить автозапуск: %w", err)
	}
	return nil
}

func RunLogin(ctx context.Context, controller *app.Controller, refresh func(context.Context) error) error {
	return platform.RunAtLogin(ctx, controller, refresh, linuxTUN.StartupWait, linuxTUN.CheckLoginNetwork)
}
