package windows

import (
	"context"
	"fmt"
	"openwe/internal/core/socks5"
	"os"
	"path/filepath"

	_ "openwe/internal/branding"
	"openwe/internal/core"
	"openwe/internal/core/tun/windows"
	"openwe/internal/profile"
	"openwe/internal/ui"
)

func Command() (int, bool) {
	if len(os.Args) == 2 && os.Args[1] == "--uninstall" {
		if err := uninstallWindows(); err != nil {
			ui.NewRemovalProgress().Finish(err)
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) == 2 && os.Args[1] == "--windows-check-network-released" {
		if err := windows.CheckNetworkReleased(); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) == 2 && os.Args[1] == "--windows-configure-install" {
		if err := configureWindowsInstall(); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) == 2 && os.Args[1] == "--windows-check-service" {
		if err := windows.CheckInstalledService(); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	}
	if len(os.Args) < 2 || (os.Args[1] != windows.WorkerCommand && os.Args[1] != windows.ServiceCommand) {
		return 0, false
	}
	executable, err := os.Executable()
	if err != nil {
		return 1, true
	}
	switch {
	case os.Args[1] == windows.WorkerCommand && len(os.Args) == 2:
		return windows.RunWorker(filepath.Dir(executable), os.Stdin, os.Stdout), true
	case os.Args[1] == windows.ServiceCommand && len(os.Args) == 3:
		if err := windows.RunService(executable, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "openwe: не удалось запустить системную службу")
			return 1, true
		}
		return 0, true
	default:
		return 2, true
	}
}

func DefaultMode() string {
	if windows.ServiceInstalled() {
		return "tun"
	}
	return "proxy"
}

func Adapter(ctx context.Context, mode, binary string, banner, _ bool) (core.Adapter, func(context.Context) error, func(), error) {
	if mode == "proxy" || banner {
		return &socks5.Proxy{Binary: binary}, nil, func() {}, nil
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return nil, nil, nil, err
	}
	client := windows.NewServiceClient(binary, filepath.Join(filepath.Dir(path), "routes.txt"))
	client.Attach(ctx)
	return client, client.Refresh, client.Detach, nil
}
