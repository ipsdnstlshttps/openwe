//go:build (!darwin && !linux && !windows) || (darwin && !cgo)

package tray

import (
	"context"
	"errors"
)

func run(_ context.Context, _ string, _ []string, _ []string) error {
	return errors.New("системный значок недоступен в этой сборке")
}
