package app

import (
	"context"
	"errors"
	"path/filepath"

	"openwe/internal/profile"
	"openwe/internal/tray"
)

type ToggleState struct {
	Enabled, Available bool
	Detail             string
}

type PuffSettings struct {
	Autoconnect, Startup, Motion, Routing, ResumeVPN, UpdateCheck, Tray ToggleState
}

type LoginStartup interface {
	State() ToggleState
	Set(context.Context, bool) error
}

type resumeAdapter interface {
	SetResumePreference(bool)
	UpdateResumePreference(context.Context, bool) error
}

type routingAdapter interface {
	SetFullWARP(bool)
	ReconnectWithRouting(context.Context, profile.Profile, string, bool) error
}

func (c *Controller) routingEditable() bool {
	state := c.Adapter.Snapshot().State
	return !c.closed && !c.busy && !c.updating && !c.stopping && (state == "disconnected" || state == "error" || state == "connected" && c.Profile != nil)
}

func (c *Controller) PuffSettings() PuffSettings {
	c.mu.Lock()
	value := PuffSettings{
		UpdateCheck: ToggleState{Enabled: !c.noUpdateCheck, Available: c.SettingsPath != ""},
		Autoconnect: ToggleState{Enabled: c.autorun, Available: c.SettingsPath != ""},
		Motion:      ToggleState{Enabled: !c.appearance.NoAnimation, Available: c.SettingsPath != ""},
	}
	if c.SettingsPath != "" {
		value.Tray = ToggleState{Available: true, Enabled: tray.Enabled(filepath.Dir(c.SettingsPath))}
	}
	if _, ok := c.Adapter.(routingAdapter); ok {
		value.Routing = ToggleState{Enabled: c.UsesFullWARP(), Available: c.SettingsPath != "" && c.routingEditable()}
	}
	if _, ok := c.Adapter.(resumeAdapter); ok {
		value.ResumeVPN = ToggleState{Enabled: c.resumeAfterVPN, Available: c.SettingsPath != ""}
	}
	c.mu.Unlock()
	value.Startup.Detail = "Доступно после системной установки Openwe."
	if c.LoginStartup != nil {
		value.Startup = c.LoginStartup.State()
	}
	return value
}

func (c *Controller) SetPuffSetting(ctx context.Context, name string, enabled bool) error {
	if name == "startup" && c.LoginStartup != nil {
		return c.LoginStartup.Set(ctx, enabled)
	}
	if name == "route" {
		return c.setRouting(ctx, enabled)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if name == "tray" {
		if c.SettingsPath == "" {
			return errors.New("не найден файл настроек")
		}
		if err := tray.SetEnabled(filepath.Dir(c.SettingsPath), enabled); err != nil {
			return err
		}
		if enabled {
			return tray.Start()
		}
		return nil
	}
	value := settings{Autorun: c.autorun, UI: c.appearance, FullWARP: c.UsesFullWARP(), ResumeAfterVPN: c.resumeAfterVPN, NoUpdateCheck: c.noUpdateCheck}
	resume, supportsResume := c.Adapter.(resumeAdapter)
	previous := value
	switch name {
	case "auto":
		value.Autorun = enabled
	case "resume-vpn":
		if !supportsResume {
			return errors.New("эта настройка недоступна")
		}
		value.ResumeAfterVPN = enabled
	case "update-check":
		value.NoUpdateCheck = !enabled
	case "motion":
		value.UI.NoAnimation = !enabled
	default:
		return errors.New("эта настройка недоступна")
	}
	if c.SettingsPath == "" {
		return errors.New("не найден файл настроек")
	}
	if err := saveSettings(c.SettingsPath, value); err != nil {
		return errors.New("не удалось сохранить настройку")
	}
	if name == "resume-vpn" {
		if err := resume.UpdateResumePreference(ctx, enabled); err != nil {
			return errors.Join(err, saveSettings(c.SettingsPath, previous))
		}
		c.resumeAfterVPN = enabled
	}
	c.autorun, c.appearance, c.noUpdateCheck = value.Autorun, value.UI, value.NoUpdateCheck
	return nil
}

func (c *Controller) setRouting(ctx context.Context, full bool) error {
	routing, ok := c.Adapter.(routingAdapter)
	c.mu.Lock()
	if !ok || c.SettingsPath == "" || !c.routingEditable() {
		c.mu.Unlock()
		return errors.New("смена маршрутизации сейчас недоступна")
	}
	previous := c.UsesFullWARP()
	save := func() error {
		value := settings{Autorun: c.autorun, UI: c.appearance, FullWARP: full, ResumeAfterVPN: c.resumeAfterVPN, NoUpdateCheck: c.noUpdateCheck}
		if err := saveSettings(c.SettingsPath, value); err != nil {
			return err
		}
		routing.SetFullWARP(full)
		return nil
	}
	if c.Adapter.Snapshot().State != "connected" {
		defer c.mu.Unlock()
		return save()
	}
	if c.Profile == nil {
		c.mu.Unlock()
		return errors.New("профиль текущего соединения недоступен")
	}
	selected, name := *c.Profile, c.preferredProfileNameLocked()
	if snap := c.Adapter.Snapshot(); snap.ProfileID != "" {
		active := c.sessionProfileLocked(snap)
		if active == nil {
			c.mu.Unlock()
			return errors.New("профиль текущего подключения недоступен")
		}
		selected, name = active.Profile, active.Name
	}
	job, cancel := context.WithCancel(ctx)
	c.connectCancel, c.busy = cancel, true
	c.workers.Add(1)
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		c.connectCancel, c.busy = nil, false
		c.mu.Unlock()
		c.workers.Done()
	}()

	err := routing.ReconnectWithRouting(job, selected, name, full)
	if job.Err() != nil {
		return job.Err()
	}
	if err == nil {
		c.mu.Lock()
		err = save()
		c.mu.Unlock()
		if err == nil {
			return nil
		}
	} else if c.Adapter.Snapshot().State == "connected" {
		// Configuration validation failed before the old tunnel was stopped.
		return err
	}
	restoreErr := routing.ReconnectWithRouting(job, selected, name, previous)
	return errors.Join(err, restoreErr)
}

// InitializeInstallSettings preserves existing preferences and explicitly saves
// the initial autoconnect policy before a login agent can start.
func InitializeInstallSettings(directory string, fresh bool) error {
	path := filepath.Join(directory, "settings.json")
	return createSettings(path, settings{Autorun: fresh, ResumeAfterVPN: true})
}
