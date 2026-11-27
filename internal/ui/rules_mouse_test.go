package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRulesMouseSelection(t *testing.T) {
	const draft = "first.example\nsecond.example\nthird.example\n"
	m := newTeaModel(context.Background(), nil, &acceptanceFeed{draft: draft})
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 16})
	m.executeCommand("/rules")
	heading, _ := m.rulesLayout()
	top, left := len(heading), terminalMargin(m.width)
	textX := left + m.ruleGutter()
	mouse := func(x, y int, action tea.MouseAction) {
		m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: action})
	}
	selected := func() string {
		if !m.selecting {
			return ""
		}
		return string(m.draft[min(m.draftCursor, m.draftAnchor):max(m.draftCursor, m.draftAnchor)])
	}
	mouse(textX+2, top+1, tea.MouseActionPress)
	mouse(textX+2, top+1, tea.MouseActionRelease)
	if m.selecting || m.draftCursor != len("first.example\nse") {
		t.Fatalf("click cursor=%d selecting=%t", m.draftCursor, m.selecting)
	}
	mouse(textX+1, top+1, tea.MouseActionPress)
	mouse(textX+5, top+1, tea.MouseActionMotion)
	mouse(textX+5, top+1, tea.MouseActionRelease)
	if got := selected(); got != "econ" {
		t.Fatalf("text selection %q", got)
	}
	mouse(left+1, top+1, tea.MouseActionPress)
	mouse(left+1, top, tea.MouseActionMotion)
	if got := selected(); got != "first.example\nsecond.example" {
		t.Fatalf("upward gutter drag %q", got)
	}
	mouse(left+1, top+2, tea.MouseActionMotion)
	mouse(left+1, top+2, tea.MouseActionRelease)
	if got := selected(); got != "second.example\nthird.example" {
		t.Fatalf("downward gutter drag %q", got)
	}
	mouse(left+1, top+1, tea.MouseActionPress)
	mouse(left+1, top+1, tea.MouseActionRelease)
	if got := selected(); got != "second.example" {
		t.Fatalf("gutter click selected %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("replacement.example")})
	if got := string(m.draft); got != strings.Replace(draft, "second.example", "replacement.example", 1) {
		t.Fatalf("typing did not replace mouse selection: %q", got)
	}
}

func TestRulesMouseUsesScrolledCellCoordinates(t *testing.T) {
	line := "# аб👩‍🔬вгд long comment"
	m := newTeaModel(context.Background(), nil, &acceptanceFeed{draft: strings.Repeat(line+"\n", 15)})
	m.Update(tea.WindowSizeMsg{Width: 17, Height: 8})
	m.executeCommand("/rules")
	m.panel.SetYOffset(4)
	m.scrollDraftX(4)
	heading, _ := m.rulesLayout()
	m.Update(tea.MouseMsg{X: terminalMargin(m.width) + m.ruleGutter() + 2, Y: len(heading), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	want := 4*len([]rune(line+"\n")) + len([]rune("# аб👩‍🔬"))
	if m.draftCursor != want || m.panel.YOffset != 4 {
		t.Fatalf("click cursor=%d want=%d offset=%d", m.draftCursor, want, m.panel.YOffset)
	}
}
