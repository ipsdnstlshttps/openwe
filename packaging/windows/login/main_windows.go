// The login executable starts the installed Openwe client without a console.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
	_ "openwe/internal/branding"
)

func main() {
	executable, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(filepath.Dir(executable)), "Openwe.exe"), "--login-startup")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
}
