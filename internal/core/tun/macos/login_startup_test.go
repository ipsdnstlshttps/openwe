//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func loginAgentFixture(t *testing.T) (*LoginAgent, string) {
	t.Helper()
	root := t.TempDir()
	agent := NewLoginAgent(root)
	agent.label = fmt.Sprintf("com.openwe.qa-%d-%d", os.Getpid(), time.Now().UnixNano())
	agent.path = filepath.Join(root, agent.label+".plist")
	agent.binary = filepath.Join(root, "startup.sh")
	agent.logPath = filepath.Join(root, "startup.log")
	marker := filepath.Join(root, "launched")
	body := "#!/bin/sh\ncase \"$1\" in\n--check-login-startup) exit 0 ;;\n--login-startup) printf 'login' > \"" + marker + "\" ;;\n*) exit 2 ;;\nesac\n"
	if err := os.WriteFile(agent.binary, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return agent, marker
}

func TestLoginAgentRespectsSystemStateAndRollsBack(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS LaunchAgent")
	}
	agent, _ := loginAgentFixture(t)
	loaded, rejected := false, false
	calls := map[string]int{}
	agent.run = func(_ context.Context, args ...string) ([]byte, error) {
		calls[args[0]]++
		switch args[0] {
		case "print-disabled":
			if rejected {
				return []byte(fmt.Sprintf("%q => disabled\n", agent.label)), nil
			}
		case "print":
			if strings.Contains(args[1], agent.label) && !loaded {
				return nil, errors.New("not loaded")
			}
		case "bootstrap":
			loaded = true
		case "bootout":
			loaded = false
		}
		return nil, nil
	}
	if state := agent.State(); state.Enabled || !state.Available {
		t.Fatalf("initial state %+v", state)
	}
	if err := agent.Set(context.Background(), true); err != nil || !agent.State().Enabled {
		t.Fatalf("enable: %v", err)
	}
	rejected = true
	if agent.State().Enabled {
		t.Fatal("ignored system-disabled item")
	}
	if err := agent.Set(context.Background(), true); err == nil {
		t.Fatal("overrode system-disabled item")
	}
	if err := agent.Set(context.Background(), false); err != nil || agent.State().Enabled {
		t.Fatalf("disable: %v", err)
	}
	if calls["bootstrap"] != 1 || calls["bootout"] != 1 {
		t.Fatalf("unexpected launchctl calls: %v", calls)
	}
	if _, err := os.Lstat(agent.path); !os.IsNotExist(err) {
		t.Fatal("managed job remained after disable")
	}
}

func TestNativeLoginAgent(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("OPENWE_QA_LAUNCHD") != "1" {
		t.Skip("isolated native launchd QA")
	}
	agent, marker := loginAgentFixture(t)
	agent.binary = filepath.Join(filepath.Dir(marker), "headless")
	build := func(version string) {
		t.Helper()
		program := fmt.Sprintf(`#include <stdio.h>
#include <string.h>
int main(int argc, char **argv) {
    if (argc != 2) return 2;
    if (!strcmp(argv[1], "--check-login-startup")) return 0;
    if (strcmp(argv[1], "--login-startup")) return 2;
    FILE *marker = fopen(%q, "w");
    if (!marker) return 1;
    fputs(%q, marker);
    return fclose(marker) != 0;
}`, marker, version)
		replacement := agent.binary + ".new"
		compile, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		cmd := exec.CommandContext(compile, "/usr/bin/clang", "-x", "c", "-o", replacement, "-")
		cmd.Stdin = strings.NewReader(program)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile native login fixture: %v %s", err, out)
		}
		if err := os.Rename(replacement, agent.binary); err != nil {
			t.Fatal(err)
		}
	}
	build("first build")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if out, err := agent.run(ctx, "print", agent.domain); err != nil {
		t.Fatalf("no GUI domain: %v %s", err, out)
	}
	t.Cleanup(func() { _ = agent.Set(context.Background(), false) })
	if err := agent.Set(ctx, true); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", agent.path).CombinedOutput(); err != nil {
		t.Fatalf("plist: %v %s", err, out)
	}
	waitForMarker := func(version string) {
		t.Helper()
		for {
			if data, err := os.ReadFile(marker); err == nil && string(data) == version {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("launchd did not execute %s", version)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	waitForMarker("first build")
	build("second build")
	if err := agent.RefreshAfterUpgrade(ctx); err != nil {
		t.Fatal(err)
	}
	waitForMarker("second build")
	if err := agent.Set(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.run(ctx, "print", agent.domain+"/"+agent.label); err == nil {
		t.Fatal("temporary LaunchAgent still registered")
	}
}
