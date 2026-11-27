//go:build darwin

package macos

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"openwe/internal/app"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const loginAgentLabel = "com.openwater.login"

type LoginAgent struct {
	mu                  sync.Mutex
	label, path, binary string
	logPath, domain     string
	run                 func(context.Context, ...string) ([]byte, error)
}

func NewLoginAgent(home string) *LoginAgent {
	data := filepath.Join(home, "Library", "Application Support", "egg")
	return &LoginAgent{
		label: loginAgentLabel, path: filepath.Join(home, "Library", "LaunchAgents", loginAgentLabel+".plist"),
		binary: filepath.Join(data, "bin", "openwe"), logPath: filepath.Join(data, "login-startup.log"),
		domain: "gui/" + strconv.Itoa(os.Getuid()),
		run: func(ctx context.Context, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
		},
	}
}

func (a *LoginAgent) plist() []byte {
	escape := func(value string) string {
		var out bytes.Buffer
		_ = xml.EscapeText(&out, []byte(value))
		return out.String()
	}
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>--login-startup</string></array>
<key>RunAtLoad</key><true/>
<key>LimitLoadToSessionType</key><string>Aqua</string>
<key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, escape(a.label), escape(a.binary), escape(a.logPath)))
}

// legacyPlist matches our prior executable at the same installation path.
func (a *LoginAgent) legacyPlist() []byte {
	var from, to bytes.Buffer
	_ = xml.EscapeText(&from, []byte(a.binary))
	_ = xml.EscapeText(&to, []byte(filepath.Join(filepath.Dir(a.binary), "openwater")))
	return bytes.Replace(a.plist(), from.Bytes(), to.Bytes(), 1)
}

func (a *LoginAgent) owned() (bool, error) {
	info, err := os.Lstat(a.path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return false, errors.New("путь LaunchAgent уже занят")
	}
	data, err := os.ReadFile(a.path)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(data, a.plist()) && !bytes.Equal(data, a.legacyPlist()) {
		return false, errors.New("путь LaunchAgent уже занят другой конфигурацией")
	}
	return true, nil
}

func (a *LoginAgent) macOSDisabled(ctx context.Context) bool {
	out, err := a.run(ctx, "print-disabled", a.domain)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		left, value, ok := strings.Cut(strings.TrimSpace(line), "=>")
		if ok && strings.Trim(strings.TrimSpace(left), `"`) == a.label {
			return strings.TrimSpace(value) == "disabled" || strings.TrimSpace(value) == "true"
		}
	}
	return false
}

func (a *LoginAgent) State() app.ToggleState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if runtime.GOOS != "darwin" {
		return app.ToggleState{Detail: "Запуск при входе поддерживается в macOS."}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !a.installedSupportsLogin(ctx) {
		return app.ToggleState{Detail: "Доступно после установки новой версии Openwe."}
	}
	on, err := a.owned()
	if err != nil {
		return app.ToggleState{Detail: err.Error()}
	}
	state := app.ToggleState{Enabled: on, Available: true}
	if on {
		if a.macOSDisabled(ctx) {
			state.Enabled = false
			state.Detail = "Запуск запрещён в системных настройках macOS."
		}
	}
	return state
}

func (a *LoginAgent) installedSupportsLogin(ctx context.Context) bool {
	if info, err := os.Stat(a.binary); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		return false
	}
	return exec.CommandContext(ctx, a.binary, "--check-login-startup").Run() == nil
}

// Set changes only the user login job. It never stops the system tunnel or
// overrides a system-disabled background item.
func (a *LoginAgent) Set(ctx context.Context, enabled bool) error {
	return a.set(ctx, enabled, false)
}

// RefreshAfterUpgrade reloads only an existing job. launchd may retain the
// previous executable's code-directory hash after an atomic replacement.
func (a *LoginAgent) RefreshAfterUpgrade(ctx context.Context) error {
	return a.set(ctx, true, true)
}

func (a *LoginAgent) set(ctx context.Context, enabled, upgrade bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	owned, err := a.owned()
	if err != nil {
		return err
	}
	if upgrade && !owned {
		return nil
	}
	job := a.domain + "/" + a.label
	if !enabled {
		if !owned {
			return nil
		}
		if _, err := a.run(ctx, "print", job); err == nil {
			if _, err := a.run(ctx, "bootout", job); err != nil {
				return errors.New("не удалось отключить LaunchAgent")
			}
		}
		return os.Remove(a.path)
	}

	if !a.installedSupportsLogin(ctx) {
		return errors.New("сначала установи новую версию Openwe")
	}
	if a.macOSDisabled(ctx) {
		if upgrade {
			return nil
		}
		return errors.New("разрешите фоновый запуск в системных настройках macOS")
	}
	oldPlist, _ := os.ReadFile(a.path)
	migrate := owned && bytes.Equal(oldPlist, a.legacyPlist()) && !bytes.Equal(oldPlist, a.plist())
	if !owned || migrate {
		if err := a.write(migrate); err != nil {
			return err
		}
	}
	// A shell outside the GUI session can prepare the next login.
	if _, err := a.run(ctx, "print", a.domain); err != nil {
		if ctx.Err() == nil {
			return nil
		}
		return ctx.Err()
	}
	if status, err := a.run(ctx, "print", job); err == nil {
		if !upgrade && !migrate && !bytes.Contains(status, []byte("OS_REASON_CODESIGNING")) {
			return nil
		}
		if _, err := a.run(ctx, "bootout", job); err != nil {
			return errors.New("не удалось перезагрузить LaunchAgent после обновления")
		}
	}
	if _, err := a.run(ctx, "bootstrap", a.domain, a.path); err != nil {
		if !owned {
			if removeErr := os.Remove(a.path); removeErr != nil {
				return errors.Join(errors.New("macOS не запустила LaunchAgent"), removeErr)
			}
		}
		return errors.New("macOS не запустила LaunchAgent. Проверьте разрешение фонового запуска.")
	}
	return nil
}

func (a *LoginAgent) write(replace bool) error {
	if err := os.MkdirAll(filepath.Dir(a.path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(a.path), ".openwe-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(a.plist())
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return errors.Join(writeErr, closeErr)
	}
	if replace {
		return os.Rename(file.Name(), a.path)
	}
	return os.Link(file.Name(), a.path)
}
