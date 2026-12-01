package windows

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	win "golang.org/x/sys/windows"
	"openwe/internal/ui"
)

//go:embed uninstall_windows.ps1
var uninstallScript string

func uninstallWindows() error {
	user, err := win.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("не удалось определить владельца установки Openwe: %w", err)
	}
	system, err := win.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("не удалось найти системную программу удаления: %w", err)
	}
	powershell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	frames, err := removalFrames()
	if err != nil {
		return err
	}
	script := fmt.Sprintf("$owOwner='%s'; $owCaller=%d; $owFrames='%s';\n%s", user.User.Sid.String(), os.Getpid(), frames, uninstallScript)
	code := utf16.Encode([]rune(script))
	payload := make([]byte, len(code)*2)
	for i, character := range code {
		binary.LittleEndian.PutUint16(payload[i*2:], character)
	}
	args := "-NoLogo -NoProfile -EncodedCommand " + base64.StdEncoding.EncodeToString(payload)
	err = win.ShellExecute(0, win.StringToUTF16Ptr("runas"), win.StringToUTF16Ptr(powershell), win.StringToUTF16Ptr(args), win.StringToUTF16Ptr(system), win.SW_SHOWNORMAL)
	if err != nil {
		return fmt.Errorf("Windows не запустила удаление Openwe: %w", err)
	}
	return nil
}

func removalFrames() (string, error) {
	var frames [2][7]string
	failed := errors.New("removal failed")
	for i := range frames {
		plain := i == 1
		for index := ui.RemovalCheck; index <= ui.RemovalFiles; index++ {
			frames[i][index] = ui.RemovalScreen(index, false, nil, plain)
			frames[i][index+4] = ui.RemovalScreen(index, false, failed, plain)
		}
		frames[i][3] = ui.RemovalScreen(ui.RemovalFiles, true, nil, plain)
	}
	var compressed bytes.Buffer
	zipper := gzip.NewWriter(&compressed)
	if err := json.NewEncoder(zipper).Encode(frames); err != nil {
		_ = zipper.Close()
		return "", err
	}
	if err := zipper.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(compressed.Bytes()), nil
}
