// Package xray runs the shared Xray binary operations used by SOCKS5 and TUN.
package xray

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"openwe/internal/core"
	"openwe/internal/profile"
)

func Probe(ctx context.Context, binary string) (core.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version")
	ConfigureProcess(cmd)
	out, err := cmd.Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) < 2 || fields[0] != "Xray" || strings.Trim(fields[1], "0123456789.") != "" {
		return core.Info{}, errors.New("не удалось получить версию Xray")
	}
	return core.Info{Available: true, Version: fields[1], Compatible: true}, nil
}

func ValidateProfile(ctx context.Context, binary string, p profile.Profile) error {
	if _, err := Probe(ctx, binary); err != nil {
		return err
	}
	config, err := p.XrayProxyConfig(17890)
	if err != nil {
		return err
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return ValidateConfig(ctx, binary, data)
}

// ValidateConfig checks generated JSON without exposing the subprocess output.
func ValidateConfig(ctx context.Context, binary string, data []byte) error {
	dir, err := os.MkdirTemp("", "egg-check-")
	if err != nil {
		return errors.New("не удалось создать временный конфиг")
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "config.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		return errors.New("не удалось записать временный конфиг")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", "-test", "-c", path)
	cmd.Dir = dir
	ConfigureProcess(cmd)
	// No stdout/stderr: upstream diagnostics may contain credentials or config data.
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("проверка ядра превысила время ожидания")
		}
		return errors.New("Xray отклонил профиль; исходный вывод скрыт для защиты секретов")
	}
	return nil
}
