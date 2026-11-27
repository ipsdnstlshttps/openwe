package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"openwe/internal/core"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestWheelOnlyScrollsTheActiveContent(t *testing.T) {
	feed := &acceptanceFeed{state: "connected"}
	for i := 0; i < 35; i++ {
		feed.events = append(feed.events, core.ServiceEvent{Time: time.Now(), Message: fmt.Sprintf("Событие %d", i)})
		feed.draft += "domain:very-long-domain-entry.example.test\n"
	}
	m := newTeaModel(context.Background(), nil, feed)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	for _, screen := range []string{"logs", "rules", "puff"} {
		m.executeCommand("/" + screen)
		m.panel.GotoTop()
		top := 2
		if screen == "rules" {
			top = len(m.rulesHeading())
			m.draftCursor, m.draftAnchor, m.selecting = 2, 0, true
			m.refreshDraft()
		}
		m.Update(tea.MouseMsg{X: 3, Y: 0, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
		if m.panel.YOffset != 0 {
			t.Fatalf("%s wheel on title scrolled", screen)
		}
		caret, anchor, draft, selected, choosing := m.draftCursor, m.draftAnchor, string(m.draft), m.puffSelected, m.selecting
		m.Update(tea.MouseMsg{X: 3, Y: top + 1, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
		if m.panel.YOffset != 3 {
			t.Fatalf("%s wheel moved %d rows, want 3", screen, m.panel.YOffset)
		}
		if screen == "logs" {
			m.refreshLogs()
			if m.panel.YOffset != 3 {
				t.Fatal("journal reset on refresh")
			}
		}
		if screen == "rules" {
			m.Update(tea.MouseMsg{X: 10, Y: top + 1, Button: tea.MouseButtonWheelRight, Action: tea.MouseActionPress})
			if m.draftX == 0 || m.panel.YOffset != 3 {
				t.Fatal("horizontal wheel failed or moved vertical position")
			}
		}
		if m.draftCursor != caret || m.draftAnchor != anchor || m.selecting != choosing || string(m.draft) != draft || m.puffSelected != selected {
			t.Fatalf("%s wheel changed focus, selection, or content", screen)
		}
		m.leaveScreen()
	}
}

func TestCompactFailedMenuKeepsActionsAndInput(t *testing.T) {
	m := &teaModel{width: 24, height: 8, state: "error", detail: "другой VPN", menuOpen: true, input: []rune{'/'}, cursor: 1}
	rows, y, _, visible := m.dashboard()
	got := ansi.Strip(strings.Join(rows, "\n"))
	if visible != 1 || y == 0 || !strings.Contains(got, "Конфликт VPN.") || !strings.Contains(got, "/logs /connect") || !strings.Contains(got, "> /") {
		t.Fatalf("compact dashboard: %q", got)
	}
	if len(rows) > 8 || strings.Contains(m.View(), "\x1b[48;2;255;224;138m") {
		t.Fatal("compact dashboard exceeded 24×8")
	}
}

func TestRulesColorMatchesParser(t *testing.T) {
	line := "  domain:example.org # comment"
	m := &teaModel{theme: dashboardTheme{colors: termenv.TrueColor}, draftCursor: 200}
	tests := map[string][]string{
		line:              {"194;176;246", "155;217;193", "129;137;154"},
		"192.0.2.0/24":    {"155;199;238"},
		"2001:db8::/32":   {"155;199;238"},
		"ip:192.0.2.0/24": {"242;161;170"},
		"domain:":         {"194;176;246"},
	}
	for text, codes := range tests {
		got := m.paintRule(text, 0, false)
		if ansi.Strip(got) != text {
			t.Fatalf("highlight changed value: %q", ansi.Strip(got))
		}
		for _, code := range codes {
			if !strings.Contains(got, code) {
				t.Fatalf("missing color %s in %s", code, got)
			}
		}
	}
}
