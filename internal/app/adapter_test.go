package app

import (
	"context"
	"openwe/internal/core"
	"openwe/internal/profile"
)

type profileAdapter struct {
	state core.Snapshot
}

func (a *profileAdapter) Probe(context.Context) (core.Info, error)        { return core.Info{}, nil }
func (a *profileAdapter) Validate(context.Context, profile.Profile) error { return nil }
func (a *profileAdapter) Start(context.Context, profile.Profile) error    { return nil }
func (a *profileAdapter) Stop(context.Context) error                      { return nil }
func (a *profileAdapter) Snapshot() core.Snapshot                         { return a.state }
