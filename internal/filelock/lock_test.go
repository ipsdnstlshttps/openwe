package filelock

import (
	"path/filepath"
	"testing"
)

func TestExclusiveLockUntilClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.lock")
	first, err := TryOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := TryOpen(path); !IsContended(err) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("second open was not excluded: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := TryOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}
