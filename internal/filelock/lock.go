package filelock

import (
	"fmt"
	"os"
)

type contention struct{ err error }

func (e contention) Error() string { return fmt.Sprintf("file lock: %v", e.err) }

// TryOpen locks a separate file. Closing the returned handle releases the lock.
func TryOpen(path string) (*os.File, error) {
	file, err := open(path)
	if err != nil {
		return nil, err
	}
	if err := try(file); err != nil {
		_ = file.Close()
		return nil, contention{err}
	}
	return file, nil
}

func IsContended(err error) bool {
	_, ok := err.(contention)
	return ok
}
