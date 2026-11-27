//go:build !darwin && !linux && !windows

package tray

func desktopAvailable() bool { return false }
func start(string) error     { return nil }
