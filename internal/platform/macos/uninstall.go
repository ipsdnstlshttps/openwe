//go:build darwin

package macos

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func uninstallOpenwe(home string, releaseHelper func() error) error {
	if err := releaseHelper(); err != nil {
		return err
	}
	// These are the installer's user-owned artifacts. The data directory also
	// contains the active WARP registration and must survive uninstallation.
	binaries := filepath.Join(home, "Library", "Application Support", "egg", "bin")
	var failures []error
	for _, name := range []string{"ow", "openwe", "egg", "eth"} {
		link := filepath.Join(home, ".local", "bin", name)
		target, err := os.Readlink(link)
		if err != nil {
			continue
		}
		want := "openwe"
		if name == "egg" || name == "eth" {
			want = "egg"
		}
		if target == filepath.Join(binaries, want) {
			if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
				failures = append(failures, err)
			}
		}
	}
	for _, name := range []string{"openwe", "xray", "egg"} {
		path := filepath.Join(binaries, name)
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				failures = append(failures, err)
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		return fmt.Errorf("не удалось удалить файлы Openwe: %w", err)
	}
	return nil
}
