//go:build !darwin && !windows && !linux

package main

import (
	"context"
	"errors"

	"openwe/internal/app"
)

func platformLoginAgent() app.LoginStartup { return nil }

func runPlatformLogin(context.Context, *app.Controller, func(context.Context) error) error {
	return errors.New("автозапуск для этой платформы пока недоступен")
}
