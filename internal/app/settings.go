package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type settings struct {
	NoUpdateCheck  bool       `json:"noUpdateCheck,omitempty"`
	ResumeAfterVPN bool       `json:"resumeAfterVPN,omitempty"`
	FullWARP       bool       `json:"fullWARP,omitempty"`
	Autorun        bool       `json:"autorun"`
	UI             uiSettings `json:"ui,omitzero"`
}

func (c *Controller) InitSettings(path string) error {
	value := settings{}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("не удалось прочитать настройки")
	}
	if err == nil && (len(data) > 4096 || json.Unmarshal(data, &value) != nil) {
		return errors.New("повреждён файл настроек")
	}
	if os.IsNotExist(err) {
		value.Autorun = true
		value.ResumeAfterVPN = true
	}
	c.mu.Lock()
	c.SettingsPath = path
	c.autorun = value.Autorun
	c.noUpdateCheck = value.NoUpdateCheck
	c.resumeAfterVPN = value.ResumeAfterVPN
	if resume, ok := c.Adapter.(resumeAdapter); ok {
		resume.SetResumePreference(value.ResumeAfterVPN)
	}
	c.appearance = value.UI
	if routing, ok := c.Adapter.(interface{ SetFullWARP(bool) }); ok {
		routing.SetFullWARP(value.FullWARP)
	}
	c.mu.Unlock()
	return nil
}

func (c *Controller) AutoUpdateCheckEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.noUpdateCheck
}

func (c *Controller) AutoconnectEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.autorun
}

func (c *Controller) StartAutorun(ctx context.Context) bool {
	snap := c.Adapter.Snapshot()
	if snap.State == "waiting-vpn" || snap.State == "connected" || snap.State == "starting" || snap.State == "recovering" || snap.State == "stopping" || snap.Endpoint != "" {
		return false
	}
	c.mu.Lock()
	enabled := c.autorun
	hasProfile := c.Profile != nil && c.Profile.Supported()
	canPrepare := c.PrepareProfile != nil
	c.mu.Unlock()
	if !enabled {
		return false
	}
	if !hasProfile && !canPrepare {
		c.record("Autorun: профиль не выбран; подключение не запускалось.")
		return false
	}
	if result := c.connect(ctx, false); result != "" {
		c.record("Autorun: подключение не запущено.")
		return false
	}
	return true
}

func saveSettings(path string, value settings) error {
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errors.New("не удалось создать папку настроек")
	}
	data, _ := json.Marshal(value)
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// WaitForAutoconnect leaves the service owning an established TUN.
func (c *Controller) WaitForAutoconnect() {
	c.workers.Wait()
}

func createSettings(path string, value settings) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err := os.Link(file.Name(), path); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}
