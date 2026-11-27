package ui

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func (m *teaModel) contentWidth() int {
	return max(1, m.width-2*terminalMargin(m.width))
}

func (m *teaModel) inset(text string) string {
	return strings.Repeat(" ", terminalMargin(m.width)) + text
}

func (m *teaModel) rule() string {
	line := "─"
	if m.theme.colors == termenv.Ascii {
		line = "-"
	}
	return m.theme.divider(strings.Repeat(line, m.contentWidth()))
}

// footer anchors the divider and the first control row across all screens.
func (m *teaModel) footer(primary, secondary string) []string {
	rows := []string{ansi.Truncate(primary, m.contentWidth(), "")}
	if m.height >= 4 {
		rows = append([]string{m.rule()}, rows...)
	}
	if m.height >= 12 {
		rows = append(rows, ansi.Truncate(secondary, m.contentWidth(), ""))
	}
	return rows
}

func (m *teaModel) menuWidth() int { return min(m.contentWidth(), 67) }

func (m *teaModel) dashboard() ([]string, int, int, int) {
	layout := m.header()
	width := m.contentWidth()
	height := max(2, m.height)
	rows := append([]string(nil), layout.rows[:min(len(layout.rows), height-1)]...)
	if demo, ok := m.feed.(interface{ IsDemo() bool }); ok && demo.IsDemo() {
		caption := m.theme.subdued("Демо · /demo")
		if layout.statusY > 0 && ansi.StringWidth(rows[0])+ansi.StringWidth(caption) < m.width && strings.TrimSpace(ansi.Strip(rows[0])) == "" {
			rows[0] += caption
		} else if height >= 6 {
			rows = append(rows, m.inset(caption))
		}
	}
	choices := m.menuChoices()
	available := height - len(m.footer("", ""))
	rows = rows[:min(len(rows), available)]
	compact := width <= 24 && height <= 8
	notice := m.dashboardNotice().rows(width, m.theme, compact)
	minimum := len(notice)
	if len(choices) > 0 {
		minimum++
	}
	if len(rows)+minimum > available && len(rows) > layout.statusY+1 {
		rows = rows[:max(layout.statusY+1, available-minimum)]
	}

	menuRows, menuChrome := 0, 0
	if len(choices) > 0 {
		room := max(0, available-len(rows)-len(notice))
		if room >= 2 && m.menuWidth() >= 8 && !compact {
			menuChrome = 1 // The input separator also closes the menu.
		}
		menuRows = min(len(choices), max(0, room-menuChrome))
		if compact {
			menuRows = min(menuRows, 1)
		}
	}
	bodyEnd := available - menuRows - menuChrome
	for len(rows) < bodyEnd-len(notice)-1 {
		rows = append(rows, "")
	}
	for _, line := range notice[:min(len(notice), max(0, bodyEnd-len(rows)))] {
		rows = append(rows, m.inset(line))
	}
	for len(rows) < bodyEnd {
		rows = append(rows, "")
	}

	selected := min(m.menuIndex, len(choices)-1)
	first := max(0, selected-menuRows+1)
	menuWidth := m.menuWidth()
	left, right := "│", "│"
	if m.theme.colors == termenv.Ascii {
		left, right = "|", "|"
	}
	if menuChrome > 0 {
		name := " Команды "
		if menuRows < len(choices) {
			name = fmt.Sprintf(" %d–%d/%d ", first+1, first+menuRows, len(choices))
		}
		rows = append(rows, m.inset(m.menuHeader(name)))
	}
	menuY := len(rows)
	for i := 0; i < menuRows; i++ {
		row := m.theme.divider(left) + m.renderMenuRow(choices[first+i], menuWidth-2, first+i == selected) + m.theme.divider(right)
		if menuWidth < 3 {
			row = m.renderMenuRow(choices[first+i], menuWidth, first+i == selected)
		}
		rows = append(rows, m.inset(row))
	}
	hint := ""
	if menuRows > 0 {
		hint = "↑↓ Выбор · Tab Дополнить · Enter Выполнить · Esc Закрыть"
		if width < 58 {
			hint = "↑↓ · Tab · Enter · Esc"
		}
	}
	for _, line := range m.footer(m.prompt(width), m.theme.subdued(hint)) {
		rows = append(rows, m.inset(line))
	}
	return rows, menuY, first, menuRows
}

func (m *teaModel) menuHeader(label string) string {
	left, middle, right := "┌", "─", "┐"
	if m.theme.colors == termenv.Ascii {
		left, middle, right = "+", "-", "+"
	}
	cells := m.menuWidth() - 2
	label = ansi.Truncate(label, cells, "")
	return m.theme.divider(left + label + strings.Repeat(middle, cells-ansi.StringWidth(label)) + right)
}

func (m *teaModel) prompt(width int) string {
	const prefix = "> "
	label := m.theme.accent(prefix)
	if len(m.input) == 0 {
		return ansi.Truncate(label+m.theme.subdued("Введите / для просмотра команд."), width, "")
	}

	caret := "▏"
	if runtime.GOOS == "windows" || m.theme.colors == termenv.Ascii {
		caret = "|"
	}
	if m.cursor < len(m.input) {
		caret = "\x1b[4m" + string(m.input[m.cursor]) + Reset
	}

	// Keep enough room for the caret even when clipping a long command.
	start := 0
	available := width - len(prefix) - ansi.StringWidth(caret)
	if ansi.StringWidth(string(m.input[:m.cursor])) > available {
		start = m.cursor
		for start > 0 && ansi.StringWidth(string(m.input[start-1:m.cursor])) <= available {
			start--
		}
	}
	input := string(m.input[start:m.cursor]) + caret
	if m.cursor < len(m.input) {
		input += string(m.input[m.cursor+1:])
	} else if !m.menuOpen {
		input += m.theme.subdued(m.completionSuffix())
	}
	return ansi.Truncate(label+input, width, "")
}

func wrapCells(text string, width int) []string {
	return strings.Split(ansi.Hardwrap(ansi.Wrap(text, width, ""), width, true), "\n")
}
