//go:build !windows

package xray

import "os/exec"

func ConfigureProcess(*exec.Cmd) {}
