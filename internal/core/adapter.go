// Package core defines the shared connection contract.
package core

import (
	"context"
	"time"

	"openwe/internal/profile"
)

type Snapshot struct {
	YieldedToVPN      bool `json:",omitempty"`
	RebuildNetwork    bool `json:"-"`
	ProfileName       string
	ProfileID         string
	KillSwitchEnabled bool
	KillSwitchActive  bool
	Latency           time.Duration
	Mode              string
	State             string
	Endpoint          string
	CheckedAt         time.Time
	ConnectedAt       time.Time
	DirectDiagnostics string `json:",omitempty"`
	Progress          string `json:",omitempty"`
	Error             string
}

const WarpTraceURL = "https://www.cloudflare.com/cdn-cgi/trace"
const HealthURL = "https://cp.cloudflare.com/generate_204"

type Info struct {
	Recovery         bool `json:",omitempty"`
	ManagedInstaller bool `json:",omitempty"`
	VLESSTUN         bool `json:",omitempty"`
	Available        bool
	Version          string
	Compatible       bool
	XrayTUN          bool `json:",omitempty"`
	WireGuard        bool `json:",omitempty"`
}

// Adapter is intentionally small; future cores implement the same contract.
type Adapter interface {
	Probe(context.Context) (Info, error)
	Validate(context.Context, profile.Profile) error
	Start(context.Context, profile.Profile) error
	Stop(context.Context) error
	Snapshot() Snapshot
}
