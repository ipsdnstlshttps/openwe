// Package tray provides an optional launcher for the existing terminal client.
package tray

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"openwe/internal/filelock"
	"openwe/internal/profile"
)

func Run(sprite, palette []string) error {
	path, err := profile.DefaultPath()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if !Enabled(directory) {
		return errors.New("значок Пафа выключен в /puff")
	}
	lock, err := instanceLock(directory)
	if filelock.IsContended(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !Enabled(directory) {
					cancel()
					return
				}
			}
		}
	}()
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	err = run(ctx, executable, sprite, palette)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
