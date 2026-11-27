//go:build darwin

package macos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"openwe/internal/core"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const guardAnchor = "com.apple/000.etherquic"
const guardPath = "/private/var/db/etherquic/killswitch.json"

type pfCommand func(context.Context, string, ...string) (string, error)

func systemPF(ctx context.Context, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/sbin/pfctl", args...)
	cmd.Stdin = strings.NewReader(input)
	data, err := cmd.CombinedOutput()
	return string(data), err
}

type guardJournal struct {
	PID    int
	BootID string
	Token  string
}

func validPFRoot(output string) bool {
	lines := []string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, `scrub-anchor "com.apple/*"`) {
			continue
		}
		if line != "" && !strings.HasPrefix(line, "No ALTQ") && !strings.HasPrefix(line, "ALTQ") {
			lines = append(lines, line)
		}
	}
	return len(lines) == 1 && (lines[0] == `anchor "com.apple/*" all` || lines[0] == `anchor "com.apple/*"`)
}
func saveGuard(path string, j guardJournal) error {
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errors.New("не удалось создать запись kill switch")
	}
	data, _ := json.Marshal(j)
	f, err := os.CreateTemp(filepath.Dir(path), ".guard-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func readGuard(path string) (guardJournal, error) {
	var j guardJournal
	data, err := os.ReadFile(path)
	if err != nil {
		return j, err
	}
	if len(data) > 4096 || json.Unmarshal(data, &j) != nil || j.PID <= 0 || !regexp.MustCompile(`^[0-9]+$`).MatchString(j.Token) {
		return j, errors.New("повреждена запись kill switch")
	}
	return j, nil
}
func guardOwnerAlive(j guardJournal) bool {
	boot := dnsBootID()
	if boot != "" && j.BootID != "" && boot != j.BootID {
		return false
	}
	err := syscall.Kill(j.PID, 0)
	return err == nil || err == syscall.EPERM
}
func releasePacketGuard(ctx context.Context, run pfCommand, path string) error {
	return releasePFAnchor(ctx, run, path, guardAnchor)
}

func releasePFAnchor(ctx context.Context, run pfCommand, path, anchor string) error {
	j, err := readGuard(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if j.PID != os.Getpid() && guardOwnerAlive(j) {
		return errors.New("сначала отключите Openwe")
	}
	// Flush only our filter anchor and release only our own PF reference.
	if _, err = run(ctx, "", "-a", anchor, "-F", "rules"); err != nil {
		return errors.New("не удалось снять блокировку Openwe")
	}
	if _, err = run(ctx, "", "-X", j.Token); err != nil {
		references, e := run(ctx, "", "-s", "References")
		if e != nil || strings.Contains(references, j.Token) {
			return errors.New("не удалось освободить PF reference")
		}
	}
	if os.Remove(path) != nil {
		return errors.New("не удалось завершить снятие блокировки")
	}
	return nil
}

func RunNetworkRelease() int {
	if os.Geteuid() != 0 {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if releaseSystemNetwork(ctx) != nil {
		return 1
	}
	return 0
}

func releaseSystemNetwork(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := releasePFAnchor(ctx, systemPF, socketResetPath, socketResetAnchor); err != nil {
		return fmt.Errorf("не удалось снять TCP-фильтр Openwe: %w", err)
	}
	if err := recoverTUNDNS(ctx); err != nil {
		return fmt.Errorf("не удалось восстановить DNS: %w", err)
	}
	if err := releasePacketGuard(ctx, systemPF, guardPath); err != nil {
		return fmt.Errorf("не удалось снять kill switch: %w", err)
	}
	return nil
}

// ForceReleaseProtection keeps recovery for both the current TCP reset filter
// and journals written by older versions of the helper.
func (t *TUN) ForceReleaseProtection(ctx context.Context) error {
	t.op.Lock()
	defer t.op.Unlock()
	t.mu.Lock()
	live := t.conn != nil
	t.mu.Unlock()
	if live {
		return errors.New("сначала отключите Openwe")
	}
	if err := t.releaseNetwork(ctx); err != nil {
		return err
	}
	t.set(core.Snapshot{State: "disconnected"})
	return nil
}
