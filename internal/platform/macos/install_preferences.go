//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"openwe/internal/app"
	"openwe/internal/core/tun/macos"
	"openwe/internal/platform"
	"openwe/internal/profile"
	"openwe/internal/ui"
)

func configureInstall(kind, choice string) error {
	if kind != "fresh" && kind != "upgrade" ||
		(choice != "on" && choice != "off" && choice != "keep") {
		return errors.New("неизвестные параметры установки")
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return err
	}
	if err := app.InitializeInstallSettings(filepath.Dir(path), kind == "fresh"); err != nil {
		return err
	}
	if err := ui.EnsurePuffPhrases(filepath.Dir(path)); err != nil {
		fmt.Fprintln(os.Stderr, "Не удалось создать файл реплик Пафа:", err)
	}
	if err := profile.RefreshStandardRoutes(filepath.Join(filepath.Dir(path), "routes.txt")); err != nil {
		fmt.Fprintln(os.Stderr, "Не удалось обновить стандартные правила:", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	agent := macos.NewLoginAgent(home)
	if choice == "keep" {
		return agent.RefreshAfterUpgrade(context.Background())
	}
	if choice == "on" && kind == "upgrade" {
		if err := agent.RefreshAfterUpgrade(context.Background()); err != nil {
			return err
		}
	}
	if err := agent.Set(context.Background(), choice == "on"); err != nil {
		return err
	}
	if choice == "on" {
		fmt.Println("Фоновый запуск настроен. Его можно выключить в /puff.")
	}
	return nil
}

func checkLoginNetwork(ctx context.Context) (bool, error) {
	var active bool
	var lastError error
	err := platform.WaitAtLogin(ctx, 30*time.Second, func(ctx context.Context) (bool, error) {
		active, lastError = macos.MacOSVPNActive(ctx)
		if lastError != nil {
			lastError = fmt.Errorf("не удалось проверить активные VPN: %w", lastError)
			return false, nil
		}
		if active {
			return true, nil
		}
		// WARP preparation can need the network before the helper is asked
		// to connect. The helper separately waits for the server's actual route.
		if err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", "default").Run(); err != nil {
			lastError = errors.New("сеть не готова для фонового подключения")
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return false, errors.Join(lastError, err)
	}
	return active, nil
}
