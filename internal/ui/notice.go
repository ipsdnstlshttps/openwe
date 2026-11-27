package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const retryAction = "/connect — повторить"
const logAction = "/logs — подробности"
const actionSeparator = "  "

// Notice groups temporary feedback separately from the connection header.
type Notice struct {
	message string
	action  string
	failed  bool
	lined   bool
}

func (m *teaModel) dashboardNotice() Notice {
	if n := m.profileFeedback; n.failed && n.message != "" {
		return n
	}
	if m.state == "waiting-vpn" {
		return Notice{message: "Ожидание отключения другого VPN.\nOpenwe возобновит подключение автоматически.", lined: true}
	}
	if statusText(m.state) == "failed" {
		return Notice{message: actionableFailure(m.detail), failed: true}
	}
	if m.notice != "" {
		return Notice{message: strings.TrimSpace(safeDisplay(m.notice)), lined: true}
	}
	if m.profileFeedback.message != "" {
		return m.profileFeedback
	}
	if m.update.visible {
		return Notice{message: m.updateNotice(), lined: true}
	}
	if m.update.found != nil {
		return Notice{message: "Доступно обновление: " + m.update.found.Version, action: "/update — обновиться", lined: true}
	}
	return Notice{}
}

func actionableFailure(detail string) string {
	normalized := strings.ToLower(safeDisplay(detail))
	switch {
	case strings.Contains(normalized, "не удалось переключить и восстановить"):
		return "Не удалось переключить и восстановить предыдущий профиль. Повторите подключение."
	case strings.Contains(normalized, "другой vpn"), strings.Contains(normalized, "другое vpn"), strings.Contains(normalized, "другим vpn"):
		return "Обнаружено другое VPN-подключение. Отключите его и повторите попытку."
	case strings.Contains(normalized, "помощник"), strings.Contains(normalized, "служебный компонент"):
		return "Системный помощник недоступен. Проверьте установку Openwe."
	case strings.Contains(normalized, "таймаут"), strings.Contains(normalized, "тайм-аут"), strings.Contains(normalized, "время ожидания"):
		return "Истекло время ожидания. Проверьте подключение к сети и повторите попытку."
	case strings.Contains(normalized, "сервер регистрации"), strings.Contains(normalized, "подготовить профиль"):
		return "Не удалось подготовить профиль WARP. Проверьте доступ к интернету и повторите попытку."
	case strings.Contains(normalized, "сеть недоступна"), strings.Contains(normalized, "нет подключения к интернету"):
		return "Сеть недоступна. Проверьте подключение к интернету и повторите попытку."
	default:
		return "Пафу нужна помощь."
	}
}

func (n Notice) rows(width int, theme dashboardTheme, compact bool) []string {
	if n.message == "" {
		return nil
	}
	if !n.failed || n.lined {
		prefix := ""
		if n.lined {
			prefix = theme.accent("│") + " "
			if n.failed {
				prefix = theme.status("failed", "│") + " "
			}
			width = max(1, width-2)
		}
		var lines []string
		for _, paragraph := range strings.Split(n.message, "\n") {
			for _, line := range wrapCells(paragraph, width) {
				lines = append(lines, prefix+theme.subdued(line))
			}
		}
		if n.action != "" {
			for _, line := range wrapCells(n.action, width) {
				lines = append(lines, prefix+theme.accent(line))
			}
		}
		return lines
	}

	marker := theme.status("failed", "│") + " "
	title, detail, known := strings.Cut(n.message, ". ")
	if known {
		title += "."
	}
	if compact {
		if strings.Contains(title, "VPN") {
			title = "Конфликт VPN."
		} else if ansi.StringWidth(title) > width-2 {
			title = "Пафу нужна помощь."
		}
		detail = ""
	}
	var lines []string
	for _, line := range wrapCells(title, max(1, width-2)) {
		lines = append(lines, marker+theme.status("failed", line))
	}
	if detail != "" {
		for _, line := range wrapCells(detail, max(1, width-2)) {
			lines = append(lines, marker+theme.subdued(line))
		}
	}
	if compact || width < 24 {
		return append(lines, marker+theme.accent("/logs /connect"))
	}
	if width-2 >= ansi.StringWidth(logAction+actionSeparator+retryAction) {
		return append(lines, marker+theme.accent(logAction+actionSeparator+retryAction))
	}
	return append(lines, marker+theme.accent(logAction), marker+theme.accent(retryAction))
}

func recoveryClick(row string, x int) string {
	row = strings.TrimSpace(ansi.Strip(row))
	if strings.HasPrefix(row, "│ ") {
		row = strings.TrimPrefix(row, "│ ")
		x -= 2
	}
	if x < 0 {
		return ""
	}
	for _, action := range []struct{ label, command string }{{logAction, "/logs"}, {retryAction, "/connect"}} {
		match := action.label
		if row == "/logs /connect" {
			match = action.command
		}
		if row != action.label && row != logAction+actionSeparator+retryAction && row != "/logs /connect" {
			continue
		}
		index := strings.Index(row, match)
		if index >= 0 {
			from := ansi.StringWidth(row[:index])
			if x >= from && x < from+ansi.StringWidth(match) {
				return action.command
			}
		}
	}
	return ""
}
