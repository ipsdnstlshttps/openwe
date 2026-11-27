package windows

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"openwe/internal/core"
)

const (
	domainRule byte = iota + 1
	ipRule
	directOpened
	directFailed
)

// The worker reports fixed event IDs. Raw Xray messages never leave it.
func routingEvent(line string) byte {
	switch {
	case strings.Contains(line, "Hit route rule: [egg-warp-domain]"):
		return domainRule
	case strings.Contains(line, "Hit route rule: [egg-warp-ip]"):
		return ipRule
	case strings.Contains(line, "proxy/freedom: connection opened to tcp:"):
		return directOpened
	case strings.Contains(line, "failed to open connection to tcp:"):
		return directFailed
	default:
		return 0
	}
}

type routingDiagnostics struct {
	mu        sync.Mutex
	timestamp time.Time
	counts    [directFailed + 1]uint64
}

func (d *routingDiagnostics) Write(events []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, event := range events {
		if event >= domainRule && event <= directFailed {
			d.counts[event]++
			d.timestamp = time.Now()
		}
	}
	return len(events), nil
}

func (d *routingDiagnostics) summary() (core.ServiceEvent, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timestamp.IsZero() {
		return core.ServiceEvent{}, false
	}
	return core.ServiceEvent{Time: d.timestamp, Level: "INFO", Message: fmt.Sprintf(
		"Xray по правилам: домены %d, IP %d; прямой TCP: открыто %d, ошибок %d",
		d.counts[domainRule], d.counts[ipRule], d.counts[directOpened], d.counts[directFailed],
	)}, true
}
