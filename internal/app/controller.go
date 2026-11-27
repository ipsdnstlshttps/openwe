package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"openwe/internal/core"
	"openwe/internal/profile"
)

type Event = core.ServiceEvent

type Controller struct {
	LoginStartup     LoginStartup
	ApplyUpdate      func(directory string) error
	PrepareProfile   func(context.Context) (profile.Profile, error)
	preparationError string
	preparing        bool
	Adapter          core.Adapter
	Profile          *profile.Profile
	CatalogPath      string
	SettingsPath     string
	autorun          bool
	resumeAfterVPN   bool
	noUpdateCheck    bool
	appearance       uiSettings
	coreVersion      string
	catalog          profile.Catalog
	mu               sync.Mutex
	events           []Event
	busy             bool
	updating         bool
	closed           bool
	stopping         bool
	lastCoreError    string
	lastTransition   string
	connectCancel    context.CancelFunc
	workers          sync.WaitGroup
}

func New(adapter core.Adapter, p *profile.Profile) *Controller {
	c := &Controller{Adapter: adapter, Profile: p, lastTransition: "disconnected"}
	c.record("Интерфейс запущен.")
	if p != nil {
		c.record("Локальный профиль загружен.")
	}
	return c
}
func (c *Controller) record(message string) { c.recordLevel(message, "INFO") }

func (c *Controller) RecordUpdateCheckFailure(err error) {
	c.recordLevel("Фоновая проверка обновлений: "+err.Error(), "WARN")
}

func (c *Controller) recordLevel(message, level string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) == 100 {
		copy(c.events, c.events[1:])
		c.events = c.events[:99]
	}
	c.events = append(c.events, Event{Time: time.Now(), Message: message, Level: level})
}

func (c *Controller) recordCoreError(message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if message == c.lastCoreError {
		return
	}
	c.lastCoreError = message
	if len(c.events) == 100 {
		copy(c.events, c.events[1:])
		c.events = c.events[:99]
	}
	c.events = append(c.events, Event{Time: time.Now(), Message: message, Level: "ERR"})
}

// ConnectionStatus reports the current system TUN or local SOCKS5 state.
func (c *Controller) ConnectionStatus() (state, detail string) {
	defer func() { c.recordTransition(state, detail) }()
	snapshot := c.Adapter.Snapshot()
	c.mu.Lock()
	busy, stopping, preparing, preparationError := c.busy, c.stopping, c.preparing, c.preparationError
	c.mu.Unlock()
	if stopping {
		return "disconnecting", "остановка соединения"
	}
	if preparing && (snapshot.State == "disconnected" || snapshot.State == "error") {
		return "preparing", "подготовка профиля WARP"
	}
	if busy && snapshot.State == "disconnected" {
		return "connecting", "подключение " + c.SelectedProfileName()
	}
	if (snapshot.State == "disconnected" || snapshot.State == "error") && preparationError != "" {
		return "error", preparationError
	}
	switch snapshot.State {
	case "waiting-vpn":
		return "waiting-vpn", "Ожидание отключения другого VPN"
	case "starting":
		return "connecting", "подключение " + c.SelectedProfileName()
	case "recovering":
		return "connecting", "восстановление системного TUN"
	case "stopping":
		return "disconnecting", "остановка соединения"
	case "connected":
		if snapshot.Mode == "tun" {
			detail = "системный TUN: " + snapshot.Endpoint
			if !snapshot.CheckedAt.IsZero() {
				detail += "; HTTPS проверен"
			}
			return "connected", detail
		}
		return "connected", "локальный SOCKS5: " + snapshot.Endpoint + "; TUN выключен"
	case "error":
		c.recordCoreError(snapshot.Error)
		detail = snapshot.Error
		if snapshot.KillSwitchActive {
			detail += "; прямой выход заблокирован"
		}
		return "error", detail
	default:
		if snapshot.Mode == "tun" {
			return "disconnected", "TUN отключён"
		}
		return "disconnected", "локальный прокси отключён; TUN выключен"
	}
}

const ApplyRulesAction = "apply-saved-rules"

func (c *Controller) connect(ctx context.Context, reconnect bool) string {
	reconnector, canReconnect := c.Adapter.(interface {
		ReconnectNamed(context.Context, profile.Profile, string) error
	})
	if reconnect && !canReconnect {
		return "  Применение правил доступно в режиме TUN\n"
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return "  интерфейс завершается\n"
	}
	if c.busy || c.updating {
		c.mu.Unlock()
		return ""
	}
	if c.Profile == nil && c.PrepareProfile == nil {
		c.mu.Unlock()
		return "  профиль не загружен; запустите ow --profile /путь/к/файлу\n"
	}
	selected := c.Profile
	snapshot := c.Adapter.Snapshot()
	name := c.preferredProfileNameLocked()
	if snapshot.State == "waiting-vpn" || snapshot.State == "starting" || snapshot.State == "recovering" || snapshot.State == "stopping" || c.stopping {
		c.mu.Unlock()
		return ""
	}
	if snapshot.State == "connected" && !reconnect {
		c.mu.Unlock()
		return "  уже подключено\n"
	}
	if reconnect && snapshot.State == "connected" && snapshot.ProfileID != "" {
		active := c.sessionProfileLocked(snapshot)
		if active == nil {
			c.mu.Unlock()
			return "  профиль текущего подключения недоступен\n"
		}
		selected, name = &active.Profile, active.Name
	}
	jobCtx, cancel := context.WithCancel(ctx)
	c.connectCancel = cancel
	c.lastCoreError = ""
	c.preparationError = ""
	c.busy = true
	c.preparing = selected == nil
	c.workers.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.workers.Done()
		defer cancel()
		defer func() {
			c.mu.Lock()
			c.busy = false
			c.preparing = false
			c.connectCancel = nil
			c.mu.Unlock()
		}()
		if selected == nil {
			c.record("Подготовка локального профиля WARP.")
			prepared, err := c.PrepareProfile(jobCtx)
			if jobCtx.Err() != nil {
				return
			}
			if err != nil {
				c.mu.Lock()
				c.preparationError = err.Error()
				c.mu.Unlock()
				c.recordCoreError(err.Error())
				return
			}
			c.mu.Lock()
			c.preparing = false
			c.Profile = &prepared
			if i := profileIndex(c.catalog, profile.BuiltinWARP); i >= 0 {
				c.catalog.Entries[i].Profile = prepared
			}
			c.mu.Unlock()
			selected = &prepared
		}
		if jobCtx.Err() != nil {
			return
		}
		if reconnect {
			c.record("Проверка правил перед переподключением.")
		} else if c.Adapter.Snapshot().Mode == "tun" {
			c.record("Запрос подключения отправлен фоновой службе.")
		} else {
			c.record("Запущено подключение в режиме локального прокси.")
		}
		var err error
		if reconnect {
			err = reconnector.ReconnectNamed(jobCtx, *selected, name)
		} else if named, ok := c.Adapter.(interface {
			StartNamed(context.Context, profile.Profile, string) error
		}); ok {
			err = named.StartNamed(jobCtx, *selected, name)
		} else {
			err = c.Adapter.Start(jobCtx, *selected)
		}
		if err != nil {
			if jobCtx.Err() == nil {
				c.mu.Lock()
				c.preparationError = err.Error()
				c.mu.Unlock()
				c.recordCoreError(err.Error())
			}
		} else {
			if c.Adapter.Snapshot().Mode == "tun" {
				if c.Adapter.Snapshot().State == "connected" {
					c.record("Системный TUN создан.")
				}
			} else {
				c.record("Проверочный HTTPS-запрос прошёл через локальный прокси.")
			}
		}
	}()
	return ""
}
func (c *Controller) disconnect() error {
	c.mu.Lock()
	c.stopping = true
	c.preparationError = ""
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.stopping = false; c.mu.Unlock() }()
	c.mu.Lock()
	cancel := c.connectCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	timeout := 5 * time.Second
	if c.Adapter.Snapshot().Mode == "tun" {
		timeout = 55 * time.Second
	}
	ctx, stop := context.WithTimeout(context.Background(), timeout)
	defer stop()
	if c.Adapter.Snapshot().State == "waiting-vpn" {
		return c.Adapter.Stop(ctx)
	}
	err := c.Adapter.Stop(ctx)
	c.workers.Wait()
	// A cancelled worker may finish before entering Start; normalize its final state.
	if err == nil {
		err = c.Adapter.Stop(ctx)
	}
	return err
}
func (c *Controller) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	if detach, ok := c.Adapter.(interface{ Detach() }); ok {
		c.mu.Lock()
		cancel := c.connectCancel
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		c.workers.Wait()
		detach.Detach()
		return
	}
	c.disconnect()
}

// Handle never stores or echoes arbitrary input or sends it to a shell.
func (c *Controller) Handle(ctx context.Context, line string) (string, bool) {
	command := strings.TrimSpace(line)
	switch command {
	case "", "\n":
		return "", false
	case "/exit":
		return "", true
	case "/connect":
		return c.connect(ctx, false), false
	case ApplyRulesAction:
		return c.connect(ctx, true), false
	case "/rules":
		editor, ok := c.Adapter.(interface {
			EditRules(context.Context) (string, error)
		})
		if !ok {
			return "  /rules доступна в режиме TUN\n", false
		}
		path, err := editor.EditRules(ctx)
		if err != nil {
			return fmt.Sprintf("  %s\n  %s\n", path, err), false
		}
		if c.UsesFullWARP() {
			return "  Правила открыты в редакторе. В режиме «Всё через туннель» они не действуют.\n", false
		}
		return "  Правила открыты в редакторе. Сохраните файл и подключитесь заново.\n", false
	case "/disconnect":
		if err := c.disconnect(); err != nil {
			c.recordLevel(err.Error(), "ERR")
			return "  " + err.Error() + "\n", false
		}
		c.recordLevel("Соединение остановлено.", "OK")
		return "", false
	case "/logs":
		var out strings.Builder
		for _, event := range c.LogEvents() {
			fmt.Fprintf(&out, "  %s  %s\n", event.Time.Format("15:04:05"), event.Message)
		}
		return out.String(), false
	default:
		if strings.HasPrefix(command, "/") {
			return "  неизвестная команда; / — список действий\n", false
		}
		return "", false
	}
}

// LogEvents returns a stable time-ordered snapshot for both terminal renderers.
func (c *Controller) LogEvents() []core.ServiceEvent {
	c.mu.Lock()
	events := append([]Event(nil), c.events...)
	c.mu.Unlock()
	if source, ok := c.Adapter.(interface{ BackgroundLogs() []core.ServiceEvent }); ok {
		events = append(events, source.BackgroundLogs()...)
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time.Before(events[j].Time) })
	if summary := c.Adapter.Snapshot().DirectDiagnostics; summary != "" {
		events = append(events, Event{Time: time.Now(), Message: summary, Level: "INFO"})
	}
	return events
}

// UI transitions are recorded once for /logs, not printed over the prompt.
func (c *Controller) recordTransition(state, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state == "" || state == c.lastTransition {
		return
	}
	c.lastTransition = state
	if state == "error" {
		return
	} // recordCoreError already deduplicates the reason.
	if len(c.events) == 100 {
		copy(c.events, c.events[1:])
		c.events = c.events[:99]
	}
	level := "INFO"
	if state == "connected" {
		level = "OK"
	}
	c.events = append(c.events, Event{Time: time.Now(), Message: state + " — " + detail, Level: level})
}

func (c *Controller) LoadRulesDraft() (string, error) {
	if editor, ok := c.Adapter.(interface{ LoadRulesDraft() (string, error) }); ok {
		return editor.LoadRulesDraft()
	}
	return "", fmt.Errorf("правила доступны в режиме TUN")
}

func (c *Controller) SaveRulesDraft(text string) error {
	if editor, ok := c.Adapter.(interface{ SaveRulesDraft(string) error }); ok {
		return editor.SaveRulesDraft(text)
	}
	return fmt.Errorf("правила доступны в режиме TUN")
}

func (c *Controller) UsesFullWARP() bool {
	source, ok := c.Adapter.(interface{ UsesFullWARP() bool })
	return ok && source.UsesFullWARP()
}
