package tray

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func desktopAvailable() bool {
	var session uint32
	return windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) == nil && session != 0
}

func start(executable string) error {
	cmd := exec.Command(executable, "--tray")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
