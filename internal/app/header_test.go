package app

import (
	"context"
	"testing"

	"openwe/internal/core"
)

type headerAdapter struct{ profileAdapter }

func (a *headerAdapter) Probe(context.Context) (core.Info, error) {
	return core.Info{Available: true, Version: "26.11.9", Compatible: true}, nil
}
func TestHeaderUsesActualXrayVersion(t *testing.T) {
	adapter := &headerAdapter{}
	adapter.state = core.Snapshot{State: "starting"}
	c := New(adapter, nil)
	c.RefreshCoreVersion(context.Background())
	if c.CoreVersion() != "26.11.9" {
		t.Fatal("actual version not exposed")
	}
}
