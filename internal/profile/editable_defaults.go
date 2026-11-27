package profile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxEditableDefaultSize = 64 * 1024

func editableDefaultStamp(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".default-sha256")
}

func defaultDigest(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

func isPreviousDefault(path, text string) bool {
	stamp, err := os.ReadFile(editableDefaultStamp(path))
	return err == nil && strings.TrimSpace(string(stamp)) == defaultDigest(text)
}

func recordEditableDefault(path, text string) error {
	return writeEditableFile(editableDefaultStamp(path), defaultDigest(text)+"\n")
}

// RefreshEditableDefault updates only missing files or unchanged defaults.
// Local edits keep their exact contents across upgrades.
func RefreshEditableDefault(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		file, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(createErr, os.ErrExist) {
			return nil
		}
		if createErr != nil {
			return createErr
		}
		_, writeErr := io.WriteString(file, text)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			_ = os.Remove(path)
			return err
		}
	case err != nil:
		return err
	case !info.Mode().IsRegular() || info.Size() > maxEditableDefaultSize:
		return nil
	default:
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(file, maxEditableDefaultSize+1))
		closeErr := file.Close()
		if err := errors.Join(err, closeErr); err != nil {
			return err
		}
		if string(data) != text {
			if !isPreviousDefault(path, string(data)) {
				return nil
			}
			if err := writeEditableFile(path, text); err != nil {
				return err
			}
		}
	}
	return recordEditableDefault(path, text)
}

func writeEditableFile(path, text string) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := io.WriteString(file, text)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
