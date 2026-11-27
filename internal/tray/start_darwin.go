package tray

import (
	"os"
	"os/exec"
	"syscall"
)

func desktopAvailable() bool { return os.Getenv("SSH_CONNECTION") == "" }

func start(executable string) error {
	cmd := exec.Command(executable, "--tray")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
