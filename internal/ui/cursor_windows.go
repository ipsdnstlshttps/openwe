package ui

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	console              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleCursorInfo = console.NewProc("GetConsoleCursorInfo")
	setConsoleCursorInfo = console.NewProc("SetConsoleCursorInfo")
)

func hidePlatformCursor() {
	// Bubble Tea already hides the VT cursor. Also hide the native cursor
	// after the alternate screen is selected, for classic Windows consoles.
	info := struct{ size, visible uint32 }{}
	handle := os.Stdout.Fd()
	if ok, _, _ := getConsoleCursorInfo.Call(handle, uintptr(unsafe.Pointer(&info))); ok != 0 && info.visible != 0 {
		info.visible = 0
		setConsoleCursorInfo.Call(handle, uintptr(unsafe.Pointer(&info)))
	}
}
