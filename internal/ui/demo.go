package ui

import (
	"context"
	"fmt"
	"sync"
	"time"

	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/profile"
)

// RunDemo exercises the normal interface with in-memory state and rules.
func RunDemo(ctx context.Context) error {
	feed := &demoFeed{
		state: "connected", autorun: true, motion: true, phrases: true,
		rules: "# Демонстрационные правила\ndomain:example.org\n",
	}
	for i := 1; i <= 12; i++ {
		feed.set("preparing", "Подготовка демонстрационного профиля WARP", "INFO")
		feed.set("connected", "Демонстрационный туннель подключён", "OK")
		feed.set("disconnected", "Демонстрационный туннель остановлен", "OK")
		feed.rules += fmt.Sprintf("domain:sample-%02d.example.org\n192.0.2.0/24\n", i)
	}
	feed.set("connected", "Демонстрационный туннель подключён", "OK")
	return Run(ctx, feed.handle, feed)
}

type demoFeed struct {
	mu               sync.Mutex
	state, detail    string
	next             time.Time
	theme, rules     string
	profile, autorun bool
	motion, phrases  bool
	events           []core.ServiceEvent
}

func (*demoFeed) IsDemo() bool           { return true }
func (*demoFeed) ConnectionMode() string { return "tun" }
func (*demoFeed) UsesFullWARP() bool     { return true }
func (*demoFeed) CoreLabel() string      { return "Xray — ядро не запущено в демо" }

func (d *demoFeed) set(state, detail, level string) {
	d.state, d.detail, d.next = state, detail, time.Time{}
	if len(d.events) == 50 {
		d.events = d.events[1:]
	}
	d.events = append(d.events, core.ServiceEvent{Time: time.Now(), Message: detail, Level: level})
}

func (d *demoFeed) ConnectionStatus() (string, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.next.IsZero() && !time.Now().Before(d.next) {
		switch d.state {
		case "preparing":
			d.profile = true
			d.set("connecting", "Подключение к WARP в демо", "INFO")
			d.next = time.Now().Add(1100 * time.Millisecond)
		case "connecting":
			d.set("connected", "Демонстрационный туннель подключён", "OK")
		case "disconnecting":
			d.set("disconnected", "Демонстрационный туннель остановлен", "OK")
		}
	}
	return d.state, d.detail
}

func (d *demoFeed) LogEvents() []core.ServiceEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]core.ServiceEvent(nil), d.events...)
}

func (d *demoFeed) UIOptions() (string, bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.theme, d.motion, d.phrases
}

func (d *demoFeed) LoadRulesDraft() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rules, nil
}

func (d *demoFeed) SaveRulesDraft(value string) error {
	if _, _, err := (profile.Routes{Text: value}).Parse(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rules = value
	return nil
}

func (d *demoFeed) handle(_ context.Context, command string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch command {
	case "/demo":
		return "/demo processing | connecting | connected | disconnecting | disconnected | failed | unknown", false
	case "/demo processing":
		d.set("preparing", "Подготовка демонстрационного профиля WARP", "INFO")
	case "/demo connecting":
		d.set("connecting", "Подключение к WARP в демо", "INFO")
	case "/demo connected":
		d.set("connected", "Демонстрационный туннель подключён", "OK")
	case "/demo disconnecting":
		d.set("disconnecting", "Демонстрационное отключение", "INFO")
	case "/demo disconnected":
		d.set("disconnected", "Демонстрационный туннель остановлен", "OK")
	case "/demo failed":
		d.set("error", "Обнаружено другое VPN-подключение (имитация).", "ERR")
	case "/demo unknown":
		d.set("error", "Демонстрационный сбой без известной причины.", "ERR")
	case "/connect", app.ApplyRulesAction:
		if d.state != "connected" || command == app.ApplyRulesAction {
			if d.profile {
				d.set("connecting", "Подключение к WARP в демо", "INFO")
			} else {
				d.set("preparing", "Подготовка демонстрационного профиля WARP", "INFO")
			}
			d.next = time.Now().Add(1100 * time.Millisecond)
		}
	case "/disconnect":
		if d.state == "connected" {
			d.set("disconnecting", "Демонстрационное отключение", "INFO")
			d.next = time.Now().Add(600 * time.Millisecond)
		}
	case "/exit":
		return "", true
	default:
		return "Неизвестная команда. Введите /help.", false
	}
	return "", false
}

func (d *demoFeed) PuffSettings() app.PuffSettings {
	d.mu.Lock()
	defer d.mu.Unlock()
	return app.PuffSettings{
		Autoconnect: app.ToggleState{Enabled: d.autorun, Available: true},
		Motion:      app.ToggleState{Enabled: d.motion, Available: true},
		Startup:     app.ToggleState{Detail: "В демо автозапуск не регистрируется."},
	}
}

func (d *demoFeed) SetPuffSetting(_ context.Context, name string, enabled bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch name {
	case "auto":
		d.autorun = enabled
	case "motion":
		d.motion = enabled
	}
	return nil
}
