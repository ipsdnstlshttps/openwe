package ui

import (
	"strings"
	"time"

	"openwe/internal/core"

	"github.com/charmbracelet/x/ansi"
)

func mirroredFailure(a, b core.ServiceEvent) bool {
	const prefix = "failed — "
	if a.Level != "ERR" || b.Level != "ERR" || b.Time.Sub(a.Time).Abs() > 2*time.Second {
		return false
	}
	left, helperA := strings.CutPrefix(strings.TrimSpace(a.Message), prefix)
	right, helperB := strings.CutPrefix(strings.TrimSpace(b.Message), prefix)
	return helperA != helperB && left == right && left != ""
}

func (m *teaModel) logRows(event core.ServiceEvent) []string {
	width := max(1, m.panel.Width)
	level := event.Level
	badge := padLabel(level, 4)
	switch level {
	case "OK":
		badge = m.theme.status("connected", badge)
	case "ERR":
		badge = m.theme.status("failed", badge)
	case "WARN":
		badge = m.theme.status("connecting", badge)
	default:
		badge = m.theme.subdued(badge)
	}
	prefix := m.theme.subdued(event.Time.Format("15:04:05")) + "  " + badge
	message := safeDisplay(event.Message)
	if width < 24 {
		return append([]string{ansi.Truncate(prefix, width, "")}, wrapCells(message, width)...)
	}
	prefix += "  "
	start := ansi.StringWidth(prefix)
	lines := wrapCells(message, width-start)
	lines[0] = prefix + lines[0]
	indent := strings.Repeat(" ", start)
	for i := 1; i < len(lines); i++ {
		lines[i] = indent + lines[i]
	}
	return lines
}

func (m *teaModel) screenTitle(title string) string {
	width := m.contentWidth()
	back := "Esc Назад"
	if width < ansi.StringWidth(title)+ansi.StringWidth(back)+1 {
		back = "Esc"
	}
	gap := max(1, width-ansi.StringWidth(title)-ansi.StringWidth(back))
	return "\x1b[1m" + title + Reset + strings.Repeat(" ", gap) + m.theme.accent(back)
}

func (m *teaModel) rulesHeading() []string {
	title := "Правила"
	if string(m.draft) != m.saved {
		title += " " + m.theme.status("connecting", "*")
	}
	return []string{m.screenTitle(title), m.rule()}
}

func (m *teaModel) rulesLayout() ([]string, []string) {
	width := m.contentWidth()
	notice := Notice{message: profileErrorText(m.notice), lined: true, failed: m.ruleErrorLine > 0}
	rows := notice.rows(width, m.theme, false)
	actions := "Ctrl+S Сохранить · F5 Применить · Esc Назад"
	if m.fullWARP() {
		actions = "Ctrl+S Сохранить · F5 Сохранить · Esc Назад"
	}
	if width < 43 || m.height < 12 {
		actions = "Ctrl+S · F5 · Esc"
	}
	return m.panelChrome(m.rulesHeading(), rows[:min(2, len(rows))], actions)
}

func (m *teaModel) panelChrome(heading, notice []string, actions string) ([]string, []string) {
	footer := m.footer(m.theme.subdued(actions), "")
	body := m.height - len(footer)
	heading = heading[:min(len(heading), max(0, body-1))]
	room := max(0, body-len(heading)-1)
	if room < len(notice) {
		notice = append([]string(nil), notice[:room]...)
		if room > 0 {
			notice[room-1] = ansi.Truncate(notice[room-1]+"…", m.contentWidth(), "…")
		}
	}
	return heading, append(append([]string(nil), notice...), footer...)
}

func (m *teaModel) panelLayout() ([]string, []string) {
	switch m.screen {
	case "profiles":
		return m.profileChrome()
	case "puff":
		hint := "↑↓ Выбор · Enter Изменить · PgUp/PgDn Прокрутка · Esc Назад"
		if m.contentWidth() < 62 {
			hint = "↑↓ · Enter · PgUp/PgDn · Esc"
		}
		return m.panelChrome([]string{m.screenTitle("Паф"), m.rule()}, nil, hint)
	case "logs":
		hint := "↑↓ Прокрутка · E Последняя ошибка · Y Копировать · End Новые · Esc Назад"
		if m.contentWidth() < 70 {
			hint = "↑↓ · E Ошибка · Y Копировать · Esc"
		}
		return m.panelChrome([]string{m.screenTitle("Журнал"), m.rule()}, m.journal.notice.rows(m.contentWidth(), m.theme, false), hint)
	case "rules":
		return m.rulesLayout()
	}
	return nil, nil
}

func (m *teaModel) View() string {
	if m.screen == "" {
		rows, _, _, _ := m.dashboard()
		return strings.Join(rows, "\n")
	}
	heading, footer := m.panelLayout()
	lines := append([]string(nil), heading...)
	body := max(0, m.height-len(footer))
	if m.panel.Height > 0 {
		content := strings.Split(m.panel.View(), "\n")
		if m.screen == "logs" {
			for i, line := range content {
				content[i] = m.highlightLogLine(i+m.panel.YOffset, line)
			}
		}
		lines = append(lines, content[:min(len(content), max(0, body-len(lines)))]...)
	}
	for len(lines) < body {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	for i, line := range lines {
		lines[i] = m.inset(ansi.Truncate(line, m.contentWidth(), "…"))
	}
	return strings.Join(lines, "\n")
}
