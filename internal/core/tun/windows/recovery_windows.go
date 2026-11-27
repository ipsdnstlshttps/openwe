package windows

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	win "golang.org/x/sys/windows"
	"openwe/internal/core/tun"
)

func serviceIntentJournal(executable, owner string) tun.IntentJournal {
	// SystemBootEnvironmentInformation begins with the boot session GUID.
	var info [32]byte
	query := win.NewLazySystemDLL("ntdll.dll").NewProc("NtQuerySystemInformation")
	if query.Find() != nil {
		return tun.IntentJournal{}
	}
	status, _, _ := query.Call(90, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)), 0)
	if status != 0 || [16]byte(info[:16]) == [16]byte{} {
		return tun.IntentJournal{}
	}
	directory := filepath.Join(filepath.Dir(executable), "recovery")
	descriptor, err := win.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return tun.IntentJournal{}
	}
	path, err := win.UTF16PtrFromString(directory)
	if err != nil {
		return tun.IntentJournal{}
	}
	security := win.SecurityAttributes{Length: uint32(unsafe.Sizeof(win.SecurityAttributes{})), SecurityDescriptor: descriptor}
	if err := win.CreateDirectory(path, &security); err != nil && !errors.Is(err, win.ERROR_ALREADY_EXISTS) {
		return tun.IntentJournal{}
	}
	attrs, err := win.GetFileAttributes(path)
	if err != nil || attrs&win.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return tun.IntentJournal{}
	}
	if dir, err := os.Stat(directory); err != nil || !dir.IsDir() {
		return tun.IntentJournal{}
	}
	return tun.IntentJournal{Path: filepath.Join(directory, "connection-intent.json"), Boot: hex.EncodeToString(info[:16]), Owner: owner}
}
