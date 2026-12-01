package windows

import (
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	win "golang.org/x/sys/windows"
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
	script := fmt.Sprintf("$owOwner='%s'; $owCaller=%d;\n%s", user.User.Sid.String(), os.Getpid(), uninstallScript)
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
