package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/chzyer/readline"
	"github.com/muesli/termenv"
)

const (
	RemovalCheck = iota
	RemovalSystem
	RemovalFiles
)

// RemovalScreen renders a snapshot of the real operation using the dashboard header.
func RemovalScreen(phase int, done bool, err error, plain bool) string {
	state, label, phrase := "processing", "removing", "Собираю вещи.."
	if phase > RemovalCheck {
		phrase = "Сворачиваюсь.."
	}
	if err != nil {
		state, label, phrase = "failed", "failed", "Кажется, я застрял.."
	} else if done {
		state, label, phrase = "connected", "removed", "До встречи!"
	}
	if plain {
		if err != nil {
			return "Openwe: removal stopped. Try again."
		}
		if done {
			return "Openwe removed. Profiles, rules and settings were preserved."
		}
		labels := [...]string{"Checking installation", "Removing system components", "Cleaning up"}
		return fmt.Sprintf("Openwe [%d/3] %s", phase+1, labels[phase])
	}

	width := readline.GetScreenWidth()
	if width <= 0 {
		width = 80
	}
	theme := dashboardTheme{colors: terminalColors(), light: !lipgloss.HasDarkBackground()}
	if theme.colors == termenv.Ascii {
		return RemovalScreen(phase, done, err, true)
	}
	lines := layoutDashboardHeader(width, 24, theme, state, label, phrase, -1, false).rows
	lines = append(lines, "")
	for i, name := range []string{"Проверка установки", "Удаление системных компонентов", "Завершение удаления"} {
		markerState := "disconnected"
		switch {
		case done || i < phase:
			markerState = "connected"
		case i == phase && err != nil:
			markerState = "failed"
		case i == phase:
			markerState = "processing"
		}
		line := stateMarker(markerState, theme.colors) + " " + name
		lines = append(lines, theme.status(markerState, ansi.Truncate(line, width, "")))
	}
	if done {
		lines = append(lines, "", "Удаление завершено.", "Профили, правила и настройки сохранены.")
	} else if err != nil {
		lines = append(lines, "", "Удаление остановлено, попробуйте еще раз.")
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "")
	}
	return strings.Join(lines, "\n")
}

// RemovalProgress keeps ANSI frames in one terminal area. Call Refresh after
// another process may have moved the cursor, for example to prompt for sudo.
type RemovalProgress struct {
	plain bool
	lines int
	phase int
}

func NewRemovalProgress() *RemovalProgress {
	return &RemovalProgress{plain: !readline.DefaultIsTerminal() || terminalColors() == termenv.Ascii}
}

func (p *RemovalProgress) Step(phase int) { p.phase = phase; p.draw(false, nil) }
func (p *RemovalProgress) Refresh()       { p.lines = 0 }
func (p *RemovalProgress) Finish(err error) {
	p.draw(err == nil, err)
}

func (p *RemovalProgress) draw(done bool, err error) {
	frame := RemovalScreen(p.phase, done, err, p.plain)
	if p.lines > 0 {
		fmt.Printf("\x1b[%dF\x1b[J", p.lines)
	}
	fmt.Println(frame)
	if !p.plain {
		p.lines = strings.Count(frame, "\n") + 1
	}
}
