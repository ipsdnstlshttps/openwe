package app

import (
	"context"
	"errors"
	"os"
	"time"

	"openwe/internal/release"
)

func (c *Controller) UpdateAllowed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.updateAllowedLocked()
}

func (c *Controller) updateAllowedLocked() bool {
	s := c.Adapter.Snapshot()
	return !c.closed && !c.busy && !c.updating && !c.stopping &&
		(s.State == "disconnected" || s.State == "error") && s.Endpoint == "" && !s.KillSwitchActive
}

func (c *Controller) InstallUpdate(ctx context.Context, releaseClient release.Client, update release.Update) error {
	if c.ApplyUpdate == nil {
		return release.ErrUnavailable
	}
	c.mu.Lock()
	if !c.updateAllowedLocked() {
		c.mu.Unlock()
		return errors.New("Отключите Openwe или отмените ожидание, затем повторите обновление.")
	}
	c.updating = true
	c.workers.Add(1)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.updating = false
		c.mu.Unlock()
		c.workers.Done()
	}()
	directory, err := os.MkdirTemp("", "openwe-release-")
	if err != nil {
		return errors.New("не удалось подготовить папку обновления")
	}
	defer os.RemoveAll(directory)
	job, finish := context.WithTimeout(ctx, 3*time.Minute)
	defer finish()
	if err := releaseClient.Download(job, update, directory); err != nil {
		return err
	}
	// The installer rechecks the helper immediately before replacing the service.
	s := c.Adapter.Snapshot()
	if s.State != "disconnected" && s.State != "error" || s.Endpoint != "" || s.KillSwitchActive {
		return errors.New("Обновление отложено: состояние подключения изменилось.")
	}
	if err := c.ApplyUpdate(directory); err != nil {
		return err
	}
	c.recordLevel("Обновление Openwe установлено. Перезапустите интерфейс.", "OK")
	return nil
}
