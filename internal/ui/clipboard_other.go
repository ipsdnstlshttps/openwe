//go:build !darwin && !windows

package ui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

func copyToClipboard(ctx context.Context, text string) error {
	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "":
		if path, err := exec.LookPath("wl-copy"); err == nil {
			cmd := exec.CommandContext(ctx, path)
			cmd.Stdin = strings.NewReader(text)
			return cmd.Run()
		}
	case os.Getenv("DISPLAY") != "":
		if path, err := exec.LookPath("xclip"); err == nil {
			cmd := exec.CommandContext(ctx, path, "-selection", "clipboard")
			cmd.Stdin = strings.NewReader(text)
			return cmd.Run()
		}
	}
	return errors.New("системный буфер обмена недоступен")
}
