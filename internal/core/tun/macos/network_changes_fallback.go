//go:build darwin && !cgo

package macos

import "context"

func networkChanges(context.Context) <-chan struct{} { return nil }
