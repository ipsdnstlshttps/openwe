package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultProfileDoesNotInventOrScanProfiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if got := defaultProfile(); got != "" {
		t.Fatal("missing default profile should not select a file")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	directory := "openwe"
	if runtime.GOOS == "darwin" {
		directory = "egg"
	}
	path := filepath.Join(base, directory, "profile.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not loaded by discovery"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := defaultProfile(); got != path {
		t.Fatal("saved profile was not selected")
	}
}
