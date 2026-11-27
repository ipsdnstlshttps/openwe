//go:build darwin

package macos

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUninstallPreservesProfileAndForeignCommands(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "Library", "Application Support", "egg")
	bin, local := filepath.Join(app, "bin"), filepath.Join(home, ".local", "bin")
	for _, dir := range []string{bin, local} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	owned := filepath.Join(local, "openwe")
	foreign := filepath.Join(local, "ow")
	profile := filepath.Join(app, "warp-registration.json")
	executable := filepath.Join(bin, "openwe")
	for file, data := range map[string]string{profile: "existing registration", foreign: "foreign command", executable: "Openwe"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(executable, owned); err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("active helper")
	if err := uninstallOpenwe(home, func() error { return refusal }); !errors.Is(err, refusal) {
		t.Fatalf("uninstall ignored helper refusal: %v", err)
	}
	if _, err := os.Lstat(owned); err != nil {
		t.Fatal(err)
	}
	if err := uninstallOpenwe(home, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{executable, owned} {
		if _, err := os.Lstat(removed); !os.IsNotExist(err) {
			t.Fatalf("still installed: %s (%v)", removed, err)
		}
	}
	for file, want := range map[string]string{profile: "existing registration", foreign: "foreign command"} {
		if data, err := os.ReadFile(file); err != nil || string(data) != want {
			t.Fatalf("modified %s: %v", file, err)
		}
	}
}
