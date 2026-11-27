package tray

import (
	"errors"
	"os"
	"path/filepath"

	"openwe/internal/filelock"
	"openwe/internal/profile"
)

// Start launches one tray per user, independently of the terminal UI.
func Start() error {
	if !desktopAvailable() {
		return nil
	}
	path, err := profile.DefaultPath()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if !Enabled(directory) {
		return nil
	}
	lock, err := instanceLock(directory)
	if filelock.IsContended(err) {
		return nil
	}
	if err != nil {
		return err
	}
	lock.Close()

	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	return start(executable)
}

func instanceLock(directory string) (*os.File, error) {
	if directory == "" {
		return nil, errors.New("не найдена папка значка Пафа")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	return filelock.TryOpen(filepath.Join(directory, "tray.lock"))
}
