package tray

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

//go:embed tray_windows.ps1
var windowsScript string

func run(ctx context.Context, executable string, sprite, palette []string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	powershell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	chars := utf16.Encode([]rune(windowsScript))
	encoded := make([]byte, 2*len(chars))
	for i, char := range chars {
		binary.LittleEndian.PutUint16(encoded[2*i:], char)
	}
	cmd := exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	var image bytes.Buffer
	if err := png.Encode(&image, puffIcon(sprite, palette)); err != nil {
		return err
	}
	cmd.Env = append(os.Environ(), "OPENWE_TRAY_EXE="+executable, "OPENWE_TRAY_PARENT="+strconv.Itoa(os.Getpid()), "OPENWE_TRAY_PUFF="+base64.StdEncoding.EncodeToString(image.Bytes()))
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
