package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"os/exec"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func copyToClipboard(ctx context.Context, text string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	encoded := binary.LittleEndian.AppendUint16(nil, 0xfeff)
	for _, word := range utf16.Encode([]rune(text)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, word)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(system, "clip.exe"))
	cmd.Stdin = bytes.NewReader(encoded)
	return cmd.Run()
}
