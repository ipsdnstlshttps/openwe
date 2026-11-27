package tray

import (
	"context"
	_ "embed"
	"encoding/base64"
	"os"
	"os/exec"
)

//go:embed tray_linux.py
var linuxScript string

func run(ctx context.Context, executable string, sprite, palette []string) error {
	icon := puffIcon(sprite, palette)
	argb := make([]byte, 0, len(icon.Pix))
	for i := 0; i < len(icon.Pix); i += 4 {
		argb = append(argb, icon.Pix[i+3], icon.Pix[i], icon.Pix[i+1], icon.Pix[i+2])
	}
	cmd := exec.CommandContext(ctx, "python3", "-c", linuxScript, executable, base64.StdEncoding.EncodeToString(argb))
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
