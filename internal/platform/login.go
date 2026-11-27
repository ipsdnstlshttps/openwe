package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"openwe/internal/app"
)

func WaitAtLogin(ctx context.Context, timeout time.Duration, check func(context.Context) (bool, error)) error {
	wait, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		attempt, cancel := context.WithTimeout(wait, 2*time.Second)
		done, err := check(attempt)
		cancel()
		if err != nil || done {
			return err
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-tick.C:
		}
	}
}

func waitForLoginHelper(ctx context.Context, refresh func(context.Context) error) error {
	var lastError error
	err := WaitAtLogin(ctx, 25*time.Second, func(ctx context.Context) (bool, error) {
		lastError = refresh(ctx)
		return lastError == nil, nil
	})
	if err != nil {
		return fmt.Errorf("системный помощник не готов: %w", errors.Join(err, lastError))
	}
	return nil
}

func RunAtLogin(ctx context.Context, controller *app.Controller, refresh func(context.Context) error, waitForTunnel time.Duration, otherVPN func(context.Context) (bool, error)) error {
	if !controller.AutoconnectEnabled() {
		return nil
	}
	if err := waitForLoginHelper(ctx, refresh); err != nil {
		return err
	}
	if state, _ := controller.ConnectionStatus(); state == "connected" {
		return nil
	}
	active, err := otherVPN(ctx)
	if err != nil {
		return err
	}
	if active {
		fmt.Fprintln(os.Stderr, "Фоновое подключение пропущено: активен другой VPN.")
		return nil
	}
	if !controller.StartAutorun(ctx) {
		return nil
	}
	controller.WaitForAutoconnect()
	switch state, detail := controller.ConnectionStatus(); state {
	case "error":
		return errors.New(detail)
	case "connected":
		fmt.Fprintln(os.Stderr, "Фоновое подключение установлено.")
		return nil
	}
	if err := WaitAtLogin(ctx, waitForTunnel, func(ctx context.Context) (bool, error) {
		if err := refresh(ctx); err != nil {
			return false, err
		}
		state, detail := controller.ConnectionStatus()
		switch state {
		case "connected":
			return true, nil
		case "error", "disconnected", "disconnecting":
			return false, errors.New(detail)
		}
		return false, nil
	}); err != nil {
		return fmt.Errorf("фоновое подключение не установлено: %w", err)
	}
	fmt.Fprintln(os.Stderr, "Фоновое подключение установлено.")
	return nil
}
