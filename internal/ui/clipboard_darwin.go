package ui

import (
	"context"
	"os/exec"
	"strings"
)

func copyToClipboard(ctx context.Context, text string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/pbcopy")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
