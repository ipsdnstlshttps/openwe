package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"openwe/internal/core/socks5"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/chzyer/readline"
	"openwe/internal/app"
	"openwe/internal/profile"
	"openwe/internal/tray"
	"openwe/internal/ui"
	"openwe/internal/warp"
)

// Only the explicitly saved per-user profile is selected automatically.
// Merely opening the UI never starts networking.
func defaultProfile() string {
	path, err := profile.DefaultPath()
	if err != nil {
		return ""
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return ""
	}
	return path
}

func prepareWARP(ctx context.Context, corePath, directory string) (profile.Profile, error) {
	proxy := &socks5.Proxy{Binary: corePath}
	if _, err := proxy.Probe(ctx); err != nil {
		return profile.Profile{}, err
	}
	return warp.Prepare(ctx, directory, func(ctx context.Context, p profile.Profile) error {
		_, err := proxy.TestProfile(ctx, p)
		return err
	})
}

func terminalContext(independent bool) (context.Context, context.CancelFunc) {
	if runtime.GOOS == "windows" && independent {
		// Console close has a system deadline. Let Windows terminate this client;
		// the service owns the tunnel and continues independently.
		return signal.NotifyContext(context.Background(), os.Interrupt)
	}
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func run() int {
	if code, handled := platformCommand(); handled {
		return code
	}
	mode := flag.String("mode", defaultPlatformMode(), "системный TUN или локальный SOCKS5 (proxy)")
	profilePath := flag.String("profile", defaultProfile(), "профиль Xray WARP .json")
	corePath := flag.String("core", defaultCore(), "путь к Xray-core")
	prepare := flag.Bool("prepare-warp", false, "подготовить локальный профиль WARP через SOCKS5")
	login := flag.Bool("login-startup", false, "фоновый запуск при входе в систему")
	demo := flag.Bool("demo", false, "демонстрация интерфейса без сетевого подключения")
	startTray := flag.Bool("start-tray", false, "запустить значок Openwe в фоне")
	trayMode := flag.Bool("tray", false, "запустить значок Openwe в системной панели")
	banner := flag.Bool("banner", false, "напечатать только баннер")
	version := flag.Bool("version", false, "показать версию Openwe")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "используйте --profile для пути к конфигу")
		return 2
	}
	if *version {
		fmt.Println("Openwe " + ui.AppVersion)
		return 0
	}
	if *startTray {
		if err := tray.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
		return 0
	}
	if *trayMode {
		if err := tray.Run(ui.PuffArtwork()); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
		return 0
	}
	if *demo {
		ctx, cancel := terminalContext(true)
		defer cancel()
		if err := ui.RunDemo(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
		return 0
	}
	if !*banner && !*prepare && (*login || readline.DefaultIsTerminal()) {
		_ = tray.Start()
	}
	loginAgent := platformLoginAgent()
	if *login && (loginAgent == nil || *mode != "tun" || *banner || *prepare || !loginAgent.State().Enabled) {
		return 0
	}
	if *prepare {
		path, err := profile.DefaultPath()
		if err == nil {
			ctx, cancel := terminalContext(false)
			defer cancel()
			_, err = prepareWARP(ctx, *corePath, filepath.Dir(path))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
		fmt.Println("Локальный профиль WARP готов.")
		return 0
	}
	explicitProfile := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "profile" {
			explicitProfile = true
		}
	})
	var selected *profile.Profile
	if *profilePath != "" {
		loaded, err := profile.Load(*profilePath)
		switch {
		case err == nil:
			selected = &loaded
		case explicitProfile || !errors.Is(err, profile.ErrFormat):
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
	}
	if *mode != "proxy" && *mode != "tun" {
		fmt.Fprintln(os.Stderr, "openwe: режим tun или proxy")
		return 2
	}
	ctx, cancel := terminalContext(*mode == "tun" && !*login)
	defer cancel()
	adapter, refresh, detach, err := platformAdapter(ctx, *mode, *corePath, *banner, *login)
	if err != nil {
		fmt.Fprintln(os.Stderr, "openwe:", err)
		return 1
	}
	defer detach()
	controller := app.New(adapter, selected)
	controller.LoginStartup = loginAgent
	controller.ApplyUpdate = platformUpdateInstaller()
	storePath, storeErr := profile.CatalogPath()
	if storeErr == nil {
		storeErr = controller.InitProfiles(storePath, !explicitProfile)
	}
	if storeErr != nil {
		fmt.Fprintln(os.Stderr, "openwe: не удалось загрузить список профилей")
		return 1
	}
	if err := controller.InitSettings(filepath.Join(filepath.Dir(storePath), "settings.json")); err != nil {
		fmt.Fprintln(os.Stderr, "openwe:", err)
		return 1
	}
	if !explicitProfile {
		controller.PrepareProfile = func(ctx context.Context) (profile.Profile, error) {
			return prepareWARP(ctx, *corePath, filepath.Dir(storePath))
		}
	}
	if *login {
		defer controller.Close()
		if err := runPlatformLogin(ctx, controller, refresh); err != nil {
			fmt.Fprintln(os.Stderr, "openwe:", err)
			return 1
		}
		return 0
	}
	probeCtx, stopProbe := context.WithTimeout(ctx, 2*time.Second)
	controller.RefreshCoreVersion(probeCtx)
	stopProbe()
	if *banner {
		fmt.Print(ui.DashboardBanner("disconnected"))
		return 0
	}
	defer controller.Close()
	controller.StartAutorun(ctx)
	if err := ui.Run(ctx, controller.Handle, controller); err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintln(os.Stderr, "openwe: ошибка терминального ввода")
		return 1
	}
	return 0
}
func main() { os.Exit(run()) }
