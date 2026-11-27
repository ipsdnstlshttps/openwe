package ui

import (
	"context"
	"fmt"
	"time"

	"openwe/internal/release"

	tea "github.com/charmbracelet/bubbletea"
)

type releaseSource interface {
	UpdateAllowed() bool
	InstallUpdate(context.Context, release.Client, release.Update) error
}

type updatePanel struct {
	client                                                         release.Client
	found                                                          *release.Update
	checking, manual, installing, confirmation, confirm, installed bool
	message                                                        string
	visible                                                        bool
}

type updateResult struct {
	release *release.Update
	err     error
}

type updateInstalled struct{ err error }

func (m *teaModel) autoUpdateCheckEnabled() bool {
	source, ok := m.feed.(interface{ AutoUpdateCheckEnabled() bool })
	return !ok || source.AutoUpdateCheckEnabled()
}

func (m *teaModel) checkUpdate(manual bool) tea.Cmd {
	if !manual && !m.autoUpdateCheckEnabled() {
		return nil
	}
	p := &m.update
	if p.checking {
		p.manual = p.manual || manual
		return nil
	}
	if !p.client.Available() {
		if manual {
			p.message = "Канал обновлений недоступен."
		}
		return nil
	}
	p.checking, p.manual, p.message = true, manual, ""
	client, ctx := p.client, m.ctx
	return func() tea.Msg {
		job, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		found, err := client.CheckCached(job, AppVersion, manual)
		return updateResult{found, err}
	}
}

func (m *teaModel) openUpdate() tea.Cmd {
	p := &m.update
	p.visible, p.confirmation, p.confirm = true, false, false
	if p.found != nil || p.installed {
		return nil
	}
	return m.checkUpdate(true)
}

func (m *teaModel) canUpdate() bool {
	source, ok := m.feed.(releaseSource)
	return ok && !m.busy && source.UpdateAllowed()
}

func (m *teaModel) updateNotice() string {
	p := &m.update
	title := "Текущая версия: " + AppVersion + "\n"
	switch {
	case p.installing:
		return title + "Загрузка и проверка обновления…"
	case p.checking:
		return title + "Проверка обновлений…"
	case p.message != "":
		return title + safeDisplay(p.message)
	case p.found == nil:
		return title + "Новых обновлений нет."
	}

	result := "Доступно обновление: " + p.found.Version
	if !m.canUpdate() {
		return title + result + " · установка после отключения"
	}
	if !p.confirmation {
		return title + result + " · Enter — установить"
	}
	choice := "› Отмена   Установить"
	if p.confirm {
		choice = "  Отмена › Установить"
	}
	return title + result + fmt.Sprintf(" (%.1f МиБ)\n", float64(p.found.Size)/(1<<20)) + choice
}

func (m *teaModel) updateKey(key string) (bool, tea.Cmd) {
	p := &m.update
	if p.installing {
		return true, nil
	}
	if key == "esc" && p.visible {
		if p.confirmation {
			p.confirmation, p.confirm = false, false
		} else {
			p.visible = false
		}
		return true, nil
	}
	if !p.visible || p.found == nil || !m.canUpdate() || statusText(m.state) == "failed" || m.state == "waiting-vpn" {
		return false, nil
	}
	switch key {
	case "up", "down", "left", "right", "tab":
		if p.confirmation {
			p.confirm = !p.confirm
			return true, nil
		}
	case "enter":
		if !p.confirmation {
			p.confirmation, p.confirm = true, false
			return true, nil
		}
		p.confirmation = false
		if !p.confirm {
			return true, nil
		}
		p.installing, p.confirm = true, false
		source := m.feed.(releaseSource)
		client, update, ctx := p.client, *p.found, m.ctx
		return true, func() tea.Msg { return updateInstalled{source.InstallUpdate(ctx, client, update)} }
	}
	return false, nil
}
