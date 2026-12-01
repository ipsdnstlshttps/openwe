//go:build darwin

package macos

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"openwe/internal/core/socks5"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/chzyer/readline"
	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/core/tun/macos"
	"openwe/internal/platform"
	"openwe/internal/profile"
	"openwe/internal/ui"
)

func DefaultCore() string {
	executable, err := os.Executable()
	if err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
			executable = resolved
		}
		bundled := filepath.Join(filepath.Dir(executable), "..", ".tools", "xray")
		if info, err := os.Stat(bundled); err == nil && !info.IsDir() {
			return bundled
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		binary := filepath.Join(home, "Library", "Application Support", "egg", "bin", "xray")
		if info, err := os.Stat(binary); err == nil && info.Mode().IsRegular() {
			return binary
		}
	}
	if binary, err := exec.LookPath("xray"); err == nil {
		return binary
	}
	if home, err := os.UserHomeDir(); err == nil {
		binary := filepath.Join(home, "Library", "Application Support", "ethernet", "bin", "xray", "xray")
		if info, err := os.Stat(binary); err == nil && !info.IsDir() {
			return binary
		}
	}
	return "xray"
}

func DefaultMode() string { return "tun" }

func Command() (int, bool) {
	if len(os.Args) == 3 && (os.Args[1] == "--helper-daemon" || os.Args[1] == "--helper-worker") {
		uid, err := strconv.Atoi(os.Args[2])
		if err != nil {
			return 2, true
		}
		if os.Args[1] == "--helper-daemon" {
			return macos.RunHelper(uid), true
		}
		return macos.RunHelperWorker(uid), true
	}
	if len(os.Args) == 2 && os.Args[1] == "--network-release" {
		return macos.RunNetworkRelease(), true
	}
	if len(os.Args) == 2 && (os.Args[1] == "--hold-helper-for-install" || os.Args[1] == "--verify-installed-helper") {
		if err := macos.CheckHelperForInstall(os.Args[1] == "--hold-helper-for-install"); err != nil {
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-login-startup" {
		return 0, true
	}
	if len(os.Args) == 4 && os.Args[1] == "--configure-install" {
		if err := configureInstall(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) > 1 && os.Args[1] == "--install-helper" {
		options := flag.NewFlagSet("--install-helper", flag.ContinueOnError)
		binary := options.String("core", DefaultCore(), "путь к Xray")
		if options.Parse(os.Args[2:]) != nil || options.NArg() != 0 {
			return 2, true
		}
		if err := macos.InstallHelper(*binary); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		fmt.Println("Системный помощник Xray установлен.")
		return 0, true
	}

	if len(os.Args) == 2 && os.Args[1] == "--uninstall" {
		progress := ui.NewRemovalProgress()
		progress.Step(ui.RemovalCheck)
		home, err := os.UserHomeDir()
		if err == nil {
			progress.Step(ui.RemovalSystem)
			err = uninstallOpenwe(home, func() error {
				if err := macos.UninstallHelper(); err != nil {
					return err
				}
				if err := macos.NewLoginAgent(home).Set(context.Background(), false); err != nil {
					return err
				}
				progress.Step(ui.RemovalFiles)
				return nil
			})
		}
		progress.Finish(err)
		if err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}

	if len(os.Args) == 2 && os.Args[1] == "--uninstall-helper" {
		if err := macos.UninstallHelper(); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		fmt.Println("Служебный компонент удалён.")
		return 0, true
	}

	return 0, false
}

func LoginAgent() app.LoginStartup {
	if home, err := os.UserHomeDir(); err == nil {
		return macos.NewLoginAgent(home)
	}
	return nil
}

func Adapter(ctx context.Context, mode, binary string, banner, login bool) (core.Adapter, func(context.Context) error, func(), error) {
	if mode == "proxy" || banner {
		return &socks5.Proxy{Binary: binary}, nil, func() {}, nil
	}
	if !login && readline.DefaultIsTerminal() {
		if _, err := macos.UpdateHelperOnStartup(ctx, binary); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
		}
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return nil, nil, nil, err
	}
	remote := &macos.ServiceTUN{Binary: binary, RoutesPath: filepath.Join(filepath.Dir(path), "routes.txt")}
	if !login {
		attach, finish := context.WithTimeout(ctx, 3*time.Second)
		remote.Attach(attach)
		finish()
	}
	return remote, remote.Refresh, remote.Detach, nil
}

func RunLogin(ctx context.Context, controller *app.Controller, refresh func(context.Context) error) error {
	return platform.RunAtLogin(ctx, controller, refresh, 95*time.Second, checkLoginNetwork)
}

func UpdateInstaller() func(string) error {
	return func(directory string) error {
		cmd := exec.Command("/bin/sh", filepath.Join(directory, "install-bundle.sh"), directory, "--update")
		if err := cmd.Run(); err != nil {
			return errors.New("Установка обновления не завершена. Проверьте разрешение macOS и повторите попытку.")
		}
		return nil
	}
}
