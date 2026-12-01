package linux

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/core/socks5"
	"openwe/internal/core/tun/linux"
	"openwe/internal/platform"
	"openwe/internal/profile"
	"openwe/internal/ui"
)

func Command(defaultProfile func() string) (int, bool) {
	if len(os.Args) < 2 {
		return 0, false
	}
	switch os.Args[1] {
	case "--linux-service":
		return serviceCommand(), true
	case "--linux-check-dns", "--linux-configure-install", "--linux-check-idle", "--linux-cancel-maintenance", "--uninstall":
		fresh := os.Args[1] == "--linux-configure-install" && len(os.Args) == 3 && os.Args[2] == "--fresh"
		if len(os.Args) != 2 && !fresh {
			return 2, true
		}
		var err error
		switch os.Args[1] {
		case "--linux-check-dns":
			err = linux.CheckSystemDNS(context.Background())
		case "--linux-configure-install":
			err = configureInstall(fresh)
		case "--linux-check-idle", "--linux-cancel-maintenance":
			err = changeMaintenance(os.Args[1] == "--linux-check-idle")
		case "--uninstall":
			progress := ui.NewRemovalProgress()
			progress.Step(ui.RemovalCheck)
			err = uninstall(progress)
			progress.Finish(err)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1, true
		}
		return 0, true
	case "--linux-check-service":
		if len(os.Args) != 2 {
			return 2, true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		client := linux.NewServiceClient("", "")
		info, err := client.Probe(ctx)
		if err != nil || !info.Available || !info.XrayTUN || client.Snapshot().Mode != "tun" {
			fmt.Fprintln(os.Stderr, "openwe: служба Linux не подтвердила готовность Xray")
			return 1, true
		}
		return 0, true
	case "--linux-check-tun":
	default:
		return 0, false
	}
	flags := flag.NewFlagSet("--linux-check-tun", flag.ContinueOnError)
	path := flags.String("profile", defaultProfile(), "путь к тестовому профилю")
	binary := flags.String("core", platform.FindCore("xray"), "путь к Xray")
	if flags.Parse(os.Args[2:]) != nil || flags.NArg() != 0 || *path == "" {
		flags.Usage()
		return 2, true
	}
	p, err := profile.Load(*path)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = linux.CheckTUN(ctx, p, *binary)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "openwe:", err)
		return 1, true
	}
	fmt.Println("Параметры Linux TUN и Xray проверены.")
	return 0, true
}

func configureInstall(fresh bool) error {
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
	if !fresh {
		return nil
	}
	agent := LoginAgent()
	if agent == nil {
		return errors.New("автозапуск Openwe не установлен")
	}
	return agent.Set(context.Background(), true)
}

func changeMaintenance(enable bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := linux.PrepareMaintenance(ctx, enable)
	if !errors.Is(err, linux.ErrMaintenanceUnsupported) {
		return err
	}
	if !enable {
		return nil
	}
	// Existing installations may still be running a service without maintenance RPC.
	client := linux.NewServiceClient("", "")
	if err := client.Refresh(ctx); err != nil {
		return err
	}
	state := client.Snapshot()
	if (state.State != "disconnected" && state.State != "error") || state.Endpoint != "" || state.KillSwitchActive {
		return errors.New("отключите Openwe перед переустановкой")
	}
	return nil
}

func uninstall(progress *ui.RemovalProgress) error {
	if os.Geteuid() == 0 {
		return errors.New("запустите удаление от пользователя, который устанавливал Openwe")
	}
	manager := "/usr/local/lib/openwe/manage-installation"
	info, err := os.Lstat(manager)
	if err != nil {
		return errors.New("для удаления сначала установите эту версию Openwe")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&022 != 0 {
		return errors.New("не удалось подтвердить системный установщик Openwe")
	}
	progress.Step(ui.RemovalSystem)
	cmd := exec.Command("sudo", manager, "uninstall")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	progress.Refresh()
	if err != nil {
		return fmt.Errorf("удаление системных компонентов Openwe не завершено: %w", err)
	}
	progress.Step(ui.RemovalFiles)
	if agent, err := loginAgentForUser(); err == nil {
		// The system unit has already been removed. Remove only our user's link.
		if err := agent.Set(context.Background(), false); err != nil {
			fmt.Fprintln(os.Stderr, "Openwe:", err)
		}
	}
	return nil
}

func serviceCommand() int {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "openwe: --linux-service UID /путь/к/xray")
		return 2
	}
	uid, err := strconv.Atoi(os.Args[2])
	if err != nil || uid <= 0 || uint64(uid) >= 1<<32-1 {
		fmt.Fprintln(os.Stderr, "openwe: нужен UID обычного пользователя")
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := linux.RunService(ctx, uid, os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, "openwe:", err)
		return 1
	}
	return 0
}

func DefaultMode() string {
	if linux.ServiceInstalled() || installedLoginUnit() {
		return "tun"
	}
	return "proxy"
}

func Adapter(ctx context.Context, mode, binary string, banner, login bool) (core.Adapter, func(context.Context) error, func(), error) {
	if mode == "proxy" || banner {
		return &socks5.Proxy{Binary: binary}, nil, func() {}, nil
	}
	if !linux.ServiceInstalled() && !login {
		return nil, nil, nil, errors.New("системная служба Openwe для Linux недоступна")
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return nil, nil, nil, err
	}
	client := linux.NewServiceClient(binary, filepath.Join(filepath.Dir(path), "routes.txt"))
	client.Attach(ctx)
	return client, client.Refresh, client.Detach, nil
}
