package ui

import tea "github.com/charmbracelet/bubbletea"

func (m *teaModel) leaveScreen() {
	screen := m.screen
	m.draftDragging = false
	m.screen, m.notice = "", ""
	if screen == "rules" && m.draftLoaded && string(m.draft) != m.saved {
		m.notice = "Несохранённый черновик доступен до выхода."
	}
}

func (m *teaModel) inScrollArea(msg tea.MouseMsg) bool {
	heading, _ := m.panelLayout()
	top := len(heading)
	left := terminalMargin(m.width)
	return msg.X >= left && msg.X < left+m.panel.Width && msg.Y >= top && msg.Y < top+m.panel.Height
}

func (m *teaModel) scrollScreen(msg tea.MouseMsg) {
	if msg.Action != tea.MouseActionPress ||
		(m.screen != "rules" && m.screen != "logs" && m.screen != "puff" && m.screen != "profiles") ||
		!m.inScrollArea(msg) {
		return
	}
	// Bubble Tea exposes both wheel and trackpad gestures as pressed mouse
	// wheel events. Consume once here to avoid a second viewport update.
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.panel.ScrollUp(3)
	case tea.MouseButtonWheelDown:
		m.panel.ScrollDown(3)
	case tea.MouseButtonWheelLeft, tea.MouseButtonWheelRight:
		if m.screen == "rules" && msg.X >= terminalMargin(m.width)+m.ruleGutter() {
			delta := 4
			if msg.Button == tea.MouseButtonWheelLeft {
				delta = -delta
			}
			m.scrollDraftX(delta)
		}
	}
}
