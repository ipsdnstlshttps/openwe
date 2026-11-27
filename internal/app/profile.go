package app

import (
	"openwe/internal/core"
	"openwe/internal/profile"
)

const defaultFileProfileName = "hummingbird"

func displayProfileName(name string) string {
	switch name {
	case "Профиль из файла", "Текущий профиль", "Птенец":
		return defaultFileProfileName
	default:
		return name
	}
}

// SelectedProfileName is a display label; credentials and server addresses
// are never substituted for a missing name.
func (c *Controller) SelectedProfileName() string {
	snap := c.Adapter.Snapshot()
	if snap.ProfileName != "" && snap.State != "disconnected" {
		c.mu.Lock()
		defer c.mu.Unlock()
		if entry := c.sessionProfileLocked(snap); entry != nil {
			return displayProfileName(entry.Name)
		}
		return displayProfileName(snap.ProfileName)
	}
	return c.PreferredProfileName()
}

func (c *Controller) PreferredProfileName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureCatalogLocked()
	return c.preferredProfileNameLocked()
}

func (c *Controller) preferredProfileNameLocked() string {
	if i := c.catalog.Selected; i >= 0 && i < len(c.catalog.Entries) {
		if name := profile.SafeName(c.catalog.Entries[i].Name); name != "" {
			return displayProfileName(name)
		}
	}
	if c.Profile == nil {
		return "профиль не выбран"
	}
	return defaultFileProfileName
}

func (c *Controller) sessionProfileLocked(snap core.Snapshot) *profile.Entry {
	if snap.ProfileID != "" {
		for i := range c.catalog.Entries {
			entry := &c.catalog.Entries[i]
			if entry.Profile.Supported() && core.ProfileID(entry.Profile) == snap.ProfileID {
				return entry
			}
		}
	}
	return nil
}
