package ui

import (
	"strings"
	"testing"
	"time"

	"openwe/internal/core"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestJournalSelectsAndCopiesWrappedError(t *testing.T) {
	feed := &acceptanceFeed{state: "error", events: []core.ServiceEvent{
		{Time: time.Now(), Level: "ERR", Message: "Сеть ещё недоступна. Не удалось проверить маршрут IPv4 через TUN."},
		{Time: time.Now(), Level: "INFO", Message: "Проверка сети"},
	}}
	m := newTeaModel(t.Context(), nil, feed)
	m.theme.colors = termenv.TrueColor
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 23})
	m.executeCommand("/logs")
	end := m.journal.lastErrorEnd
	if end < 1 {
		t.Fatal("error was not wrapped")
	}
	heading, _ := m.panelLayout()
	x, y := terminalMargin(m.width), len(heading)
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: m.width - 1, Y: y + end, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: m.width - 1, Y: y + end, Button: tea.MouseButtonNone, Action: tea.MouseActionRelease})

	got := m.journal.text()
	if !strings.Contains(got, "ERR") || !strings.Contains(strings.Join(strings.Fields(got), " "), "IPv4 через TUN.") ||
		strings.Contains(got, "Проверка сети") || strings.ContainsRune(got, '\x1b') {
		t.Fatalf("unexpected copied text: %q", got)
	}
	if !strings.Contains(m.View(), m.theme.selected(ansi.Strip(m.journal.lines[0]), "#e1e2e9", "#282c36")) {
		t.Fatalf("selected text was not highlighted: selected %q, display %q", m.journal.lines[0], strings.Split(m.View(), "\n")[y])
	}
	feed.events = append(feed.events, core.ServiceEvent{Time: time.Now(), Level: "INFO", Message: "Сеть готова"})
	m.Update(tickMsg(time.Now()))
	if m.journal.text() != got {
		t.Fatal("a new event discarded an existing selection")
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("copy shortcut did not return a clipboard operation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if m.journal.text() != got {
		t.Fatal("keyboard selection did not select the entire wrapped error")
	}
}

func TestLogSelectionKeepsGraphemeBoundaries(t *testing.T) {
	if got := logCellBoundary(" а🇫🇷б", 3); got != 2 {
		t.Fatalf("click inside a flag split the grapheme: %d", got)
	}
	if got := logCellBoundary("  ё", 3); got != 3 {
		t.Fatalf("end boundary = %d", got)
	}
}
