package ui

import (
	"context"
	"runtime"
	"strings"

	"openwe/internal/app"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const allThroughTunnel = "Всё через туннель"

type puffSettingsSource interface {
	PuffSettings() app.PuffSettings
	SetPuffSetting(context.Context, string, bool) error
}

type puffOption struct {
	key, label, value, detail string
	on, available             bool
	row                       int
}

type puffSettingResult struct{ err error }

func alignmentGap(width int, left, right string) string {
	return strings.Repeat(" ", max(1, width-ansi.StringWidth(left)-ansi.StringWidth(right)))
}

func (m *teaModel) puffSettings() []puffOption {
	value := app.PuffSettings{}
	if source, ok := m.feed.(puffSettingsSource); ok {
		value = source.PuffSettings()
	}
	toggle := func(key, label string, state app.ToggleState) puffOption {
		option := puffOption{key: key, label: label, detail: state.Detail, available: state.Available}
		switch {
		case state.Enabled:
			option.value, option.on = "[ Вкл ]", true
		case !state.Available:
			option.value = "[ Недоступно ]"
		default:
			option.value = "[ Выкл ]"
		}
		return option
	}
	mode, detail := m.routingLabel()
	if value.Routing.Detail != "" {
		detail = value.Routing.Detail
	}
	profiles := puffOption{key: "profiles", label: "Профиль подключения", value: "[ — ]"}
	if source, ok := m.feed.(profileSource); ok {
		profiles.value = "[ " + source.PreferredProfileName() + " ]"
		profiles.available = true
	}
	options := []puffOption{
		toggle("startup", "Автозапуск", value.Startup),
		toggle("auto", "Автоподключение", value.Autoconnect),
		toggle("resume-vpn", "Возврат после VPN", value.ResumeVPN),
		profiles,
		{key: "route", label: "Маршрутизация", value: "[ " + mode + " ]", detail: detail, available: value.Routing.Available, on: value.Routing.Enabled},
		toggle("motion", "Анимация Пафа", value.Motion),
		toggle("tray", "Значок Пафа в системной панели", value.Tray),
	}
	if m.update.client.Available() {
		options = append(options, toggle("update-check", "Проверка обновлений", value.UpdateCheck))
	}
	return options
}

func (m *teaModel) routingLabel() (string, string) {
	if m.fullWARP() {
		return allThroughTunnel, ""
	}
	if source, ok := m.feed.(interface{ ConnectionMode() string }); ok {
		if source.ConnectionMode() == "tun" {
			return "По правилам", ""
		}
		if source.ConnectionMode() == "proxy" {
			return "—", "Настройка маршрутизации доступна в режиме TUN."
		}
	}
	return "—", ""
}

func platformLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return runtime.GOOS
	}
}

func (m *teaModel) refreshPuff() {
	width := max(1, m.panel.Width)
	lines := []string{m.theme.accent("Настройки"), m.rule()}
	for i := range m.puffOptions {
		opt := &m.puffOptions[i]
		opt.row = len(lines)
		label := opt.label
		value := opt.value
		pending := opt.key == "route" && m.puffPendingRoute != ""
		if pending {
			value = "[ " + m.puffPendingRoute + " ]"
		}
		value = ansi.Truncate(value, max(1, width/2+4), "…")
		if ansi.StringWidth(label+" "+value) > width {
			label = ansi.Truncate(label, max(1, width-ansi.StringWidth(value)-1), "…")
		}
		gap := alignmentGap(width, label, value)
		if i == m.puffSelected && opt.available {
			left := m.theme.selected(label+gap, "#e1e2e9", "#282c36")
			if opt.key == "profiles" || opt.key == "route" && !pending {
				value = m.theme.selected(value, "#e1e2e9", "#282c36")
			} else if opt.on && opt.key != "route" {
				value = m.theme.selected(value, "#86dcb3", "#187c54")
			} else {
				value = m.theme.selected(value, "#969aa8", "#666b77")
			}
			lines = append(lines, left+value)
		} else {
			if !opt.available {
				label = m.theme.subdued(label)
			}
			if pending {
				value = m.theme.subdued(value)
			} else if opt.on && opt.key != "route" {
				value = m.theme.status("connected", value)
			}
			lines = append(lines, label+gap+value)
		}
		if opt.detail != "" {
			for _, line := range wrapCells(opt.detail, width) {
				lines = append(lines, m.theme.subdued(line))
			}
		}
	}
	if m.puffMessage != "" {
		for _, line := range wrapCells(m.puffMessage, width) {
			lines = append(lines, m.theme.status("failed", line))
		}
	}
	lines = append(lines, "", m.theme.accent("О приложении"), m.rule())
	for _, pair := range [][2]string{
		{"Версия Openwe", AppVersion},
		{"Версия Xray", strings.TrimPrefix(headerCoreLabel(m.feed), "Xray ")},
		{"Платформа", platformLabel()},
	} {
		if ansi.StringWidth(pair[0]+" "+pair[1]) > width {
			lines = append(lines, m.theme.subdued(pair[0]))
			lines = append(lines, wrapCells(pair[1], width)...)
		} else {
			lines = append(lines, m.theme.subdued(pair[0])+alignmentGap(width, pair[0], pair[1])+pair[1])
		}
	}
	lines = append(lines, "", m.theme.accent("Команды"), m.rule())
	commandWidth := 0
	commands := visibleCommands(m.update.client.Available())
	for _, c := range commands {
		commandWidth = max(commandWidth, ansi.StringWidth(c.Name))
	}
	for _, c := range commands {
		label := padLabel(c.Name, commandWidth+2)
		if width < 32 {
			lines = append(lines, wrapCells(c.Name+" "+c.Detail, width)...)
		} else {
			lines = append(lines, label+m.theme.subdued(c.Detail))
		}
	}
	m.panel.SetContent(strings.Join(lines, "\n"))
}

func (m *teaModel) movePuffSelection(step int) {
	for i := m.puffSelected + step; i >= 0 && i < len(m.puffOptions); i += step {
		if m.puffOptions[i].available {
			m.puffSelected = i
			m.refreshPuff()
			row := m.puffOptions[i].row
			if row < m.panel.YOffset {
				m.panel.SetYOffset(row)
			} else if row >= m.panel.YOffset+m.panel.Height {
				m.panel.SetYOffset(row - m.panel.Height + 1)
			}
			return
		}
	}
}

func (m *teaModel) togglePuff() tea.Cmd {
	if m.puffBusy || m.puffSelected >= len(m.puffOptions) {
		return nil
	}
	opt := m.puffOptions[m.puffSelected]
	if !opt.available {
		return nil
	}
	if opt.key == "profiles" {
		m.openProfiles("puff")
		return nil
	}
	source, ok := m.feed.(puffSettingsSource)
	if !ok {
		return nil
	}
	m.puffBusy, m.puffMessage = true, ""
	if opt.key == "route" {
		m.puffPendingRoute = allThroughTunnel
		if opt.on {
			m.puffPendingRoute = "По правилам"
		}
		m.refreshPuff()
	}
	return func() tea.Msg { return puffSettingResult{source.SetPuffSetting(m.ctx, opt.key, !opt.on)} }
}

func (m *teaModel) puffKey(key string) tea.Cmd {
	switch key {
	case "up":
		m.movePuffSelection(-1)
	case "down":
		m.movePuffSelection(1)
	case "enter", " ":
		return m.togglePuff()
	case "pgup":
		m.panel.PageUp()
	case "pgdown":
		m.panel.PageDown()
	case "home":
		m.panel.GotoTop()
	case "end":
		m.panel.GotoBottom()
	}
	return nil
}
