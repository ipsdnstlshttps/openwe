//go:build !darwin

package main

import (
	"runtime"

	"openwe/internal/platform"
)

func defaultCore() string {
	if runtime.GOOS == "windows" {
		return platform.FindCore("xray.exe")
	}
	return platform.FindCore("xray")
}

func platformUpdateInstaller() func(string) error { return nil }
