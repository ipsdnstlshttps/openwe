//go:build darwin

package macos

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelperInstallTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		wantNew       bool
	}{
		{name: "upgrade", wantNew: true},
		{name: "active service", failure: "active"},
		{name: "invalid checksum", failure: "checksum"},
		{name: "bootstrap failed", failure: "bootstrap"},
		{name: "readiness failed", failure: "readiness"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bundle, source := filepath.Join(dir, "bundle"), filepath.Join(dir, "staged")
			plist, marker := filepath.Join(dir, "daemon.plist"), filepath.Join(dir, "running")
			trace := filepath.Join(dir, "trace")
			for _, directory := range []string{bundle, source} {
				if err := os.Mkdir(directory, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, data string, mode os.FileMode) string {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), mode); err != nil {
					t.Fatal(err)
				}
				return path
			}
			for _, name := range []string{"egg-helper", "xray"} {
				write(filepath.Join(bundle, name), "old "+name, 0600)
				write(filepath.Join(source, name), "new "+name, 0600)
			}
			write(plist, "old daemon", 0600)
			write(marker, "old daemon", 0600)
			write(filepath.Join(source, "helper.plist"), "new daemon", 0600)
			if tc.failure == "checksum" {
				write(filepath.Join(source, "xray"), "damaged", 0600)
			}

			launchctl := write(filepath.Join(dir, "launchctl-fixture"), `#!/bin/sh
set -eu
printf '%s\n' "$1" >> "$QA_TRACE"
case "$1" in
  print) test -f "$QA_RUNNING" ;;
  bootout) /bin/rm -f "$QA_RUNNING" ;;
  bootstrap)
    if [ "$QA_FAILURE" = bootstrap ] && [ "$(cat "$3")" = 'new daemon' ]; then exit 1; fi
    /bin/cp "$3" "$QA_RUNNING" ;;
esac
`, 0700)
			sudo := write(filepath.Join(dir, "sudo-fixture"), `#!/bin/sh
printf '%s\n' "$5" >> "$QA_TRACE"
case "$5" in
  --hold-helper-for-install) test "$QA_FAILURE" != active ;;
  --verify-installed-helper) test "$QA_FAILURE" != readiness ;;
  *) exit 1 ;;
esac
`, 0700)
			installer := helperInstallScript(source, os.Getuid(), []byte("new egg-helper"), []byte("new xray"), []byte("new daemon"))
			// Run the generated shell transaction against temporary files and simulated launchd.
			installer = strings.NewReplacer(
				helperExecutable, bundle+"/egg-helper",
				helperDir, shellQuote(bundle),
				helperPlist, shellQuote(plist),
				"/bin/launchctl", shellQuote(launchctl),
				"/usr/bin/sudo", shellQuote(sudo),
				"/usr/bin/pgrep", "/usr/bin/false",
				"/bin/sleep 1", "/usr/bin/true",
				"-o root -g wheel ", "",
			).Replace(installer)
			if strings.Contains(installer, "/Library/") || strings.Contains(installer, "/bin/launchctl") || strings.Contains(installer, "/usr/bin/sudo") {
				t.Fatal("fixture still references the system service")
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", installer)
			cmd.Env = append(os.Environ(), "QA_FAILURE="+tc.failure, "QA_RUNNING="+marker, "QA_TRACE="+trace)
			if output, err := cmd.CombinedOutput(); (err == nil) != tc.wantNew {
				t.Fatalf("unexpected installer result: %v\n%s", err, output)
			}

			events, _ := os.ReadFile(trace)
			expected := map[string]string{
				"":          "print\n--hold-helper-for-install\nbootout\nbootstrap\n--verify-installed-helper\n",
				"active":    "print\n--hold-helper-for-install\n",
				"checksum":  "",
				"bootstrap": "print\n--hold-helper-for-install\nbootout\nbootstrap\nbootout\nbootstrap\n",
				"readiness": "print\n--hold-helper-for-install\nbootout\nbootstrap\n" +
					strings.Repeat("--verify-installed-helper\n", 10) + "bootout\nbootstrap\n",
			}[tc.failure]
			if string(events) != expected {
				t.Fatalf("incorrect transaction steps: %q", events)
			}

			generation := "old"
			if tc.wantNew {
				generation = "new"
			}
			for path, file := range map[string]string{bundle + "/egg-helper": "egg-helper", bundle + "/xray": "xray", plist: "daemon", marker: "daemon"} {
				value, err := os.ReadFile(path)
				if err != nil || string(value) != generation+" "+file {
					t.Fatalf("%s was not left in the %s release: %q, %v", file, generation, value, err)
				}
			}
			if _, err := os.Stat(bundle + ".install-lock"); !os.IsNotExist(err) {
				t.Fatalf("transaction lock was not removed: %v", err)
			}
		})
	}
}
