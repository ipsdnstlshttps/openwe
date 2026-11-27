package app

import (
	"context"
)

// The banner shows the binary's actual response, not the supported-version pin.
func (c *Controller) RefreshCoreVersion(ctx context.Context) {
	info, err := c.Adapter.Probe(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coreVersion = ""
	if err == nil {
		c.coreVersion = info.Version
	}
}
func (c *Controller) CoreVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.coreVersion == "" {
		return "недоступен"
	}
	return c.coreVersion
}
func (c *Controller) CoreLabel() string {
	return "Xray " + c.CoreVersion()
}

// ConnectionMode reports the running adapter's mode for the help screen.
func (c *Controller) ConnectionMode() string {
	return c.Adapter.Snapshot().Mode
}
