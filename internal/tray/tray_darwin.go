//go:build darwin && cgo

package tray

/*
#cgo LDFLAGS: -framework AppKit
#include <stdlib.h>
void openweTray(const char *script, const char *pixels, int width, int height);
*/
import "C"

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

func init() { runtime.LockOSThread() }

func run(ctx context.Context, executable string, sprite []string, _ []string) error {
	dir, err := os.MkdirTemp("", "openwe-tray-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "Openwe.command")
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "'"
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+quoted+"\n"), 0700); err != nil {
		return err
	}

	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	defer close(done)
	go func() {
		select {
		case <-signals:
		case <-ctx.Done():
		case <-done:
			return
		}
		_ = os.RemoveAll(dir)
		os.Exit(0)
	}()

	path, pixels := C.CString(script), C.CString(strings.Map(func(pixel rune) rune {
		if pixel == '.' || pixel == '4' {
			return '.'
		}
		return '#'
	}, strings.Join(sprite, "")))
	defer C.free(unsafe.Pointer(path))
	defer C.free(unsafe.Pointer(pixels))
	C.openweTray(path, pixels, C.int(len(sprite[0])), C.int(len(sprite)))
	return nil
}
