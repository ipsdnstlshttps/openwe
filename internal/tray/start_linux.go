package tray

import (
	"os"
	"os/exec"
)

func desktopAvailable() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("XDG_RUNTIME_DIR") != ""
}

func start(executable string) error {
	args := []string{"--user", "--collect", "--no-block", "--unit=openwe-tray", "--description=Openwe tray"}
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "XAUTHORITY", "XDG_CONFIG_HOME"} {
		if value, ok := os.LookupEnv(key); ok {
			args = append(args, "--setenv="+key+"="+value)
		}
	}
	args = append(args, "--", executable, "--tray")
	return exec.Command("systemd-run", args...).Run()
}
