package ui

import (
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

func (m *teaModel) mouseRules(msg tea.MouseMsg) bool {
	pressed := msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && m.inScrollArea(msg)
	dragged := m.draftDragging && (msg.Action == tea.MouseActionMotion && msg.Button == tea.MouseButtonLeft ||
		msg.Action == tea.MouseActionRelease && (msg.Button == tea.MouseButtonLeft || msg.Button == tea.MouseButtonNone))
	if !pressed && !dragged {
		return false
	}

	heading, _ := m.rulesLayout()
	top := len(heading)
	if dragged && msg.Action == tea.MouseActionMotion {
		switch {
		case msg.Y < top:
			m.panel.ScrollUp(1)
		case msg.Y >= top+m.panel.Height:
			m.panel.ScrollDown(1)
		}
	}
	row := m.panel.YOffset + min(max(0, msg.Y-top), max(0, m.panel.Height-1))
	column := msg.X - terminalMargin(m.width) - m.ruleGutter()
	start, end, position := m.ruleMousePosition(row, column)
	if pressed {
		m.draftDragging, m.draftLineDrag = true, column < 0
		m.draftAnchor, m.draftCursor = position, position
		if m.draftLineDrag {
			m.draftDragStart, m.draftDragEnd = start, end
			m.draftAnchor, m.draftCursor = start, end
		}
	} else if m.draftLineDrag {
		if start < m.draftDragStart {
			m.draftAnchor, m.draftCursor = m.draftDragEnd, start
		} else {
			m.draftAnchor, m.draftCursor = m.draftDragStart, end
		}
	} else {
		m.draftCursor = position
	}
	if msg.Action == tea.MouseActionRelease {
		m.draftDragging = false
	}
	m.selecting = m.draftAnchor != m.draftCursor
	m.renderDraft(false)
	return true
}

func (m *teaModel) ruleMousePosition(row, column int) (start, end, position int) {
	lines := strings.Split(string(m.draft), "\n")
	if row >= len(lines) {
		end = len(m.draft)
		return end, end, end
	}
	for _, line := range lines[:row] {
		start += utf8.RuneCountInString(line) + 1
	}
	line := lines[row]
	end = start + utf8.RuneCountInString(line)
	position = start
	target := max(0, column+m.draftX)
	graphemes := uniseg.NewGraphemes(editorDisplay(line))
	for graphemes.Next() {
		value := graphemes.Str()
		width := ansi.StringWidth(value)
		if target < width {
			break
		}
		position += utf8.RuneCountInString(value)
		target -= width
	}
	return
}
