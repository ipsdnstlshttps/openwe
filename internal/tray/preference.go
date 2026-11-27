package tray

import (
	"errors"
	"os"
	"path/filepath"
)

func marker(directory string) string {
	return filepath.Join(directory, "tray-disabled")
}

// Enabled defaults to true for existing configurations.
func Enabled(directory string) bool {
	_, err := os.Lstat(marker(directory))
	return errors.Is(err, os.ErrNotExist)
}

func SetEnabled(directory string, enabled bool) error {
	path := marker(directory)
	if enabled {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return file.Close()
}
