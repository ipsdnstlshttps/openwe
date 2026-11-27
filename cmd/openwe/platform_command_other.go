//go:build !darwin && !windows && !linux

package main

import (
	"context"
	"errors"
	"openwe/internal/core/socks5"

	"openwe/internal/core"
)

func platformCommand() (int, bool) { return 0, false }

func defaultPlatformMode() string { return "proxy" }

func platformAdapter(_ context.Context, mode, binary string, banner, _ bool) (core.Adapter, func(context.Context) error, func(), error) {
	if mode == "tun" && !banner {
		return nil, nil, nil, errors.New("системный TUN для этой платформы пока недоступен")
	}
	return &socks5.Proxy{Binary: binary}, nil, func() {}, nil
}
