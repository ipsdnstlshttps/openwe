package app

import (
	"openwe/internal/core"
	"openwe/internal/profile"
	"strings"
	"testing"
)

func TestConnectionMessagesUseProfileName(t *testing.T) {
	p := profile.Profile{Type: "xray-warp"}
	adapter := &profileAdapter{state: core.Snapshot{State: "starting"}}
	c := New(adapter, &p)
	c.catalog = profile.Catalog{Entries: []profile.Entry{{Name: "My node", Profile: p}}}
	state, detail := c.ConnectionStatus()
	if state != "connecting" || detail != "подключение My node" {
		t.Fatal("profile name missing", detail)
	}
	adapter.state = core.Snapshot{State: "connected", Mode: "tun", Endpoint: "utun20"}
	_, detail = c.ConnectionStatus()
	if !strings.Contains(detail, "системный TUN: utun20") {
		t.Fatal(detail)
	}
}

func TestConnectionTransitionDetailsAreRecordedOnce(t *testing.T) {
	adapter := &profileAdapter{state: core.Snapshot{State: "starting"}}
	c := New(adapter, nil)
	c.ConnectionStatus()
	c.ConnectionStatus()
	adapter.state = core.Snapshot{State: "connected", Mode: "tun", Endpoint: "utun20"}
	c.ConnectionStatus()
	c.ConnectionStatus()
	counts := map[string]int{}
	for _, event := range c.events {
		if strings.HasPrefix(event.Message, "connecting — ") {
			counts["connecting"]++
		}
		if strings.HasPrefix(event.Message, "connected — ") {
			counts["connected"]++
		}
	}
	if counts["connecting"] != 1 || counts["connected"] != 1 {
		t.Fatal("transition missing or duplicated in logs", counts)
	}
}
