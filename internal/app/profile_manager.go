package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"openwe/internal/core"
	"openwe/internal/profile"
)

type ProfileRow struct {
	ID, Name, Type, State              string
	Selected, Active, Waiting, Builtin bool
	Latency                            time.Duration
}

func (c *Controller) InitProfiles(path string, useSaved bool) error {
	catalog, err := profile.LoadCatalog(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.CatalogPath = path
	builtin := profile.Entry{ID: profile.BuiltinWARP, Name: "Встроенный"}
	if useSaved {
		if c.Profile != nil && c.Profile.Type == "xray-warp" {
			builtin.Profile = *c.Profile
		} else if generated, err := profile.Load(filepath.Join(filepath.Dir(path), profile.GeneratedWARPFilename)); err == nil && generated.Type == "xray-warp" {
			builtin.Profile = generated
		}
	}
	next := catalog
	next.Entries, next.Selected = []profile.Entry{builtin}, 0
	for i, entry := range catalog.Entries {
		if entry.ID == profile.BuiltinWARP || entry.Profile.Type == "xray-warp" &&
			(next.Entries[0].Profile.Type == "" || core.ProfileID(entry.Profile) == core.ProfileID(next.Entries[0].Profile)) {
			if entry.Profile.Supported() {
				next.Entries[0].Profile = entry.Profile
			}
			continue
		}
		entry.ID = core.ProfileID(entry.Profile)
		index := profileIndex(next, entry.ID)
		if index < 0 {
			index = len(next.Entries)
			next.Entries = append(next.Entries, entry)
		}
		if i == catalog.Selected {
			next.Selected = index
		}
	}
	if !useSaved && c.Profile != nil {
		entry := profile.Entry{ID: core.ProfileID(*c.Profile), Name: defaultFileProfileName, Profile: *c.Profile}
		next.Selected = profileIndex(next, entry.ID)
		if next.Selected < 0 {
			next.Selected = len(next.Entries)
			next.Entries = append(next.Entries, entry)
		}
	}
	c.applyCatalogLocked(next)
	return nil
}

func (c *Controller) ensureCatalogLocked() {
	if len(c.catalog.Entries) == 0 && c.Profile != nil {
		c.catalog = profile.Catalog{Entries: []profile.Entry{{Name: defaultFileProfileName, Profile: *c.Profile}}}
	}
}

func (c *Controller) applyCatalogLocked(catalog profile.Catalog) {
	c.catalog, c.Profile = catalog, nil
	if i := catalog.Selected; i >= 0 && i < len(catalog.Entries) && catalog.Entries[i].Profile.Supported() {
		p := catalog.Entries[i].Profile
		c.Profile = &p
	}
}

func profileIndex(catalog profile.Catalog, id string) int {
	return slices.IndexFunc(catalog.Entries, func(e profile.Entry) bool { return e.ID == id })
}

func (c *Controller) ProfileRows() []ProfileRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := c.Adapter.Snapshot()
	rows := make([]ProfileRow, 0, len(c.catalog.Entries))
	for i, e := range c.catalog.Entries {
		label := "WARP"
		if e.Profile.Type == "vless" {
			label = "VLESS"
		}
		matches := e.Profile.Supported() && snap.ProfileID == core.ProfileID(e.Profile)
		selected := i == c.catalog.Selected
		state := "disconnected"
		if matches {
			switch snap.State {
			case "connected", "waiting-vpn":
				state = snap.State
			case "starting", "recovering":
				state = "connecting"
			case "stopping":
				state = "disconnecting"
			case "error":
				state = "error"
			}
		}
		if selected && state == "disconnected" && snap.ProfileID == "" {
			switch {
			case c.preparing:
				state = "preparing"
			case c.preparationError != "" || snap.State == "error":
				state = "error"
			}
		}
		var latency time.Duration
		if state == "connected" {
			latency = snap.Latency
		}
		rows = append(rows, ProfileRow{
			ID: e.ID, Name: e.Name, Type: label, State: state, Selected: selected, Latency: latency,
			Active: state == "connected", Waiting: state == "waiting-vpn", Builtin: e.ID == profile.BuiltinWARP,
		})
	}
	return rows
}

func (c *Controller) saveCatalogLocked(next profile.Catalog) error {
	if c.CatalogPath == "" {
		return errors.New("не удалось сохранить список профилей")
	}
	if err := profile.SaveCatalog(c.CatalogPath, &next); err != nil {
		if errors.Is(err, profile.ErrCatalogChanged) {
			return err
		}
		return errors.New("не удалось сохранить список профилей")
	}
	c.applyCatalogLocked(next)
	return nil
}

func (c *Controller) EditProfiles(entries []profile.Entry) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.busy || c.updating || c.stopping {
		return 0, errors.New("дождитесь завершения текущей операции")
	}
	next := c.catalog
	next.Entries = slices.Clone(next.Entries)
	added := 0
	for _, entry := range entries {
		if entry.Profile.Type != "vless" || entry.Profile.Validate() != nil {
			return 0, errors.New("некорректный профиль VLESS")
		}
		entry.Profile.Routes = nil
		entry.ID = core.ProfileID(entry.Profile)
		if profileIndex(next, entry.ID) < 0 {
			next.Entries = append(next.Entries, entry)
			added++
		}
	}
	if added == 0 {
		return 0, errors.New("эти профили уже сохранены")
	}
	return added, c.saveCatalogLocked(next)
}

func (c *Controller) RenameProfile(id, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := profileIndex(c.catalog, id)
	if i < 0 || id == profile.BuiltinWARP {
		return errors.New("этот профиль нельзя переименовать")
	}
	if c.closed || c.busy || c.updating || c.stopping {
		return errors.New("дождитесь завершения текущей операции")
	}
	name = profile.SafeName(name)
	if name == "" || strings.Contains(name, "://") {
		return errors.New("введите допустимое имя профиля")
	}
	if v := c.catalog.Entries[i].Profile.VLESS; v != nil &&
		(strings.Contains(strings.ToLower(name), strings.ToLower(v.ID)) ||
			v.Encryption != "none" && strings.Contains(name, v.Encryption)) {
		return errors.New("имя профиля не должно содержать данные доступа")
	}
	next := c.catalog
	next.Entries = slices.Clone(next.Entries)
	next.Entries[i].Name = name
	return c.saveCatalogLocked(next)
}

func (c *Controller) DeleteProfile(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := profileIndex(c.catalog, id)
	if i < 0 || id == profile.BuiltinWARP {
		return errors.New("этот профиль нельзя удалить")
	}
	if c.closed || c.busy || c.updating || c.stopping {
		return errors.New("дождитесь завершения текущей операции")
	}
	snap := c.Adapter.Snapshot()
	if i == c.catalog.Selected || (snap.State == "connected" || snap.State == "waiting-vpn") && snap.ProfileID == core.ProfileID(c.catalog.Entries[i].Profile) {
		return errors.New("сначала выберите и примените другой профиль")
	}
	next := c.catalog
	next.Entries = slices.Delete(slices.Clone(next.Entries), i, i+1)
	if next.Selected > i {
		next.Selected--
	}
	return c.saveCatalogLocked(next)
}

func (c *Controller) SelectProfile(ctx context.Context, id string) (string, error) {
	c.mu.Lock()
	next := c.catalog
	next.Selected = profileIndex(next, id)
	if next.Selected < 0 {
		c.mu.Unlock()
		return "", errors.New("профиль не найден")
	}
	snap := c.Adapter.Snapshot()
	if c.closed || c.busy || c.updating || c.stopping || snap.State == "starting" || snap.State == "recovering" || snap.State == "stopping" {
		c.mu.Unlock()
		return "", errors.New("дождитесь завершения текущей операции")
	}
	target := next.Entries[next.Selected]
	live := snap.State == "connected" || snap.State == "waiting-vpn"
	if !live || snap.ProfileID != "" && target.Profile.Supported() && snap.ProfileID == core.ProfileID(target.Profile) {
		defer c.mu.Unlock()
		return "", c.saveCatalogLocked(next)
	}
	active := slices.IndexFunc(next.Entries, func(e profile.Entry) bool {
		return e.Profile.Supported() && snap.ProfileID == core.ProfileID(e.Profile)
	})
	if snap.State == "connected" && active < 0 {
		c.mu.Unlock()
		return "", errors.New("отключитесь перед сменой профиля: текущий профиль недоступен для восстановления")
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

	if snap.State == "waiting-vpn" {
		if err := c.Adapter.Stop(job); err != nil {
			return "", err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return "После отключения другого VPN выполните /connect.", c.saveCatalogLocked(next)
	}
	if !target.Profile.Supported() {
		if c.PrepareProfile == nil {
			return "", errors.New("подготовка профиля WARP недоступна")
		}
		prepared, err := c.PrepareProfile(job)
		if err != nil {
			return "", err
		}
		c.mu.Lock()
		c.catalog.Entries[next.Selected].Profile = prepared
		c.mu.Unlock()
		target.Profile = prepared
	}
	// A SOCKS preflight during a system connection reaches the candidate
	// through the old tunnel. The TUN adapter validates the configuration
	// before teardown and verifies connectivity on the new route.
	if _, systemTUN := c.Adapter.(routingAdapter); !systemTUN {
		probe, ok := c.Adapter.(interface {
			TestProfile(context.Context, profile.Profile) (time.Duration, error)
		})
		if !ok {
			return "", errors.New("проверка нового профиля недоступна")
		}
		check, finish := context.WithTimeout(job, 25*time.Second)
		_, err := probe.TestProfile(check, target.Profile)
		finish()
		if err != nil {
			c.recordCoreError(err.Error())
			return "", errors.New("новый профиль не прошёл проверку; текущее подключение сохранено")
		}
	}
	if state := c.Adapter.Snapshot(); state.State != "connected" || state.ProfileID != snap.ProfileID {
		return "", errors.New("состояние подключения изменилось; начните смену профиля заново")
	}
	err := c.reconnectProfile(job, target)
	if err == nil && job.Err() == nil {
		c.mu.Lock()
		err = c.saveCatalogLocked(next)
		c.mu.Unlock()
		if err == nil {
			return "Профиль подключён.", nil
		}
	}
	if job.Err() != nil {
		return "", job.Err()
	}
	if err != nil {
		c.recordCoreError(err.Error())
	}
	if state := c.Adapter.Snapshot(); state.State == "connected" && state.ProfileID == snap.ProfileID {
		return "", fmt.Errorf("не удалось переключить профиль: %w", err)
	}
	if restore := c.reconnectProfile(job, next.Entries[active]); restore == nil {
		return "", fmt.Errorf("не удалось подключить профиль «%s».\nПредыдущее подключение восстановлено.", target.Name)
	} else if job.Err() == nil {
		c.recordCoreError(restore.Error())
	}
	if job.Err() != nil {
		return "", job.Err()
	}
	err = errors.New("не удалось переключить и восстановить предыдущий профиль")
	c.mu.Lock()
	c.preparationError = err.Error()
	c.mu.Unlock()
	c.recordCoreError(err.Error())
	return "", fmt.Errorf("не удалось подключить профиль «%s».\nНе удалось восстановить предыдущее подключение.", target.Name)
}

func (c *Controller) reconnectProfile(ctx context.Context, entry profile.Entry) error {
	if routing, ok := c.Adapter.(routingAdapter); ok {
		if err := routing.ReconnectWithRouting(ctx, entry.Profile, entry.Name, c.UsesFullWARP()); err != nil {
			return err
		}
	} else {
		if err := c.Adapter.Stop(ctx); err != nil {
			return err
		}
		if err := c.Adapter.Start(ctx, entry.Profile); err != nil {
			return err
		}
	}
	snap := c.Adapter.Snapshot()
	if snap.State != "connected" || snap.ProfileID != core.ProfileID(entry.Profile) {
		return errors.New("ядро не подтвердило новый профиль")
	}
	return nil
}
