package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestInstallerPayloadAndElevationMetadata(t *testing.T) {
	out := filepath.Join(t.TempDir(), "install.cmd")
	payload := bytes.Repeat([]byte{0x00, 0x33, 0xff, 0xad}, 100)
	xrayDigest := sha([]byte("test Xray binary"))
	if err := writeInstaller(out, payload, xrayDigest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cmd, encoded, ok := strings.Cut(string(data), "::OW_PAYLOAD\r\n")
	if !ok || !strings.HasPrefix(cmd, "@echo off\r\n") || !strings.Contains(cmd, "exit /b %errorlevel%\r\n::OW_BOOTSTRAP ") {
		t.Fatal("invalid CMD header")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !bytes.Equal(decoded, payload) {
		t.Fatal("invalid embedded ZIP")
	}
	for _, part := range strings.Split(cmd, "\r\n") {
		label, blob, found := strings.Cut(part, " ")
		if !found || (label != "::OW_BOOTSTRAP" && label != "::OW_ELEVATED") {
			continue
		}
		script, err := base64.StdEncoding.DecodeString(blob)
		if err != nil || !strings.Contains(string(script), "$native -ne 9") || strings.Contains(string(script), "__OW_") {
			t.Fatalf("invalid template %s", label)
		}
		if label == "::OW_ELEVATED" {
			if !strings.Contains(string(script), "$digest -cne '"+sha(payload)+"'") {
				t.Fatal("elevated installer does not verify the expected archive digest")
			}
			if !strings.Contains(string(script), ".Hash -ieq '"+xrayDigest+"'") {
				t.Fatal("elevated installer does not check the expected Xray digest")
			}
		}
	}
}

func TestWindowsDownloadCommandSelectsVerifiedBundle(t *testing.T) {
	dir := t.TempDir()
	x64 := filepath.Join(dir, "openwe-windows-amd64.cmd")
	invalid := filepath.Join(dir, "unexpected.cmd")
	out := filepath.Join(dir, "install.cmd")
	if err := writeInstaller(x64, []byte("amd64"), sha([]byte("test Xray binary"))); err != nil {
		t.Fatal(err)
	}
	const base = "https://example.invalid/releases/0.1.35"
	if err := buildDownloadCommand(base, x64, out); err != nil {
		t.Fatal(err)
	}
	launcher, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	encoded := regexp.MustCompile(`(?m)^::OW_BOOTSTRAP ([A-Za-z0-9+/=]+)\r$`).FindSubmatch(launcher)
	if len(encoded) != 2 {
		t.Fatal("the launcher does not carry its PowerShell bootstrap")
	}
	script, err := base64.StdEncoding.DecodeString(string(encoded[1]))
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`FromBase64String\('([A-Za-z0-9+/=]+)'\)`).FindSubmatch(script)
	if len(table) != 2 {
		t.Fatal("no release table")
	}
	metadata, err := base64.StdEncoding.DecodeString(string(table[1]))
	if err != nil {
		t.Fatal(err)
	}
	var asset map[string]string
	if err := json.Unmarshal(metadata, &asset); err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(x64)
	if err != nil {
		t.Fatal(err)
	}
	if asset["url"] != base+"/"+filepath.Base(x64) || asset["sha256"] != sha(bundle) {
		t.Fatal("wrong release metadata")
	}
	if err := os.WriteFile(invalid, bundle, 0644); err != nil {
		t.Fatal(err)
	}
	if err := buildDownloadCommand(base, invalid, out); err == nil {
		t.Fatal("the launcher accepted an unexpected installer filename")
	}
}
