package ui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

type logPoint struct{ row, column int }

type journalSelection struct {
	lines        []string
	anchor, end  logPoint
	dragging     bool
	lastErrorEnd int
	notice       Notice
}

type journalCopyResult struct{ err error }

func (j *journalSelection) bounds() (logPoint, logPoint) {
	start, end := j.anchor, j.end
	if end.row < start.row || end.row == start.row && end.column < start.column {
		return end, start
	}
	return start, end
}

func (j *journalSelection) span(row, width int) (left, right int, ok bool) {
	start, end := j.bounds()
	if start == end || row < start.row || row > end.row {
		return 0, 0, false
	}
	right = width
	if row == start.row {
		left = min(start.column, width)
	}
	if row == end.row {
		right = min(end.column, width)
	}
	return left, right, true
}

func (m *teaModel) highlightLogLine(row int, line string) string {
	if row >= len(m.journal.lines) {
		return line
	}
	width := ansi.StringWidth(line)
	contentWidth := min(width, ansi.StringWidth(m.journal.lines[row]))
	left, right, ok := m.journal.span(row, contentWidth)
	if !ok || left == right {
		return line
	}
	selected := ansi.Strip(ansi.Cut(line, left, right))
	return ansi.Cut(line, 0, left) + m.theme.selected(selected, "#e1e2e9", "#282c36") + ansi.Cut(line, right, width)
}

func (j *journalSelection) text() string {
	start, end := j.bounds()
	if start == end || end.row >= len(j.lines) {
		return ""
	}
	lines := make([]string, 0, end.row-start.row+1)
	for row := start.row; row <= end.row; row++ {
		line := ansi.Strip(j.lines[row])
		left, right, _ := j.span(row, ansi.StringWidth(line))
		lines = append(lines, strings.TrimRight(ansi.Cut(line, left, right), " "))
	}
	return strings.Join(lines, "\n")
}

func (m *teaModel) copyJournal() tea.Cmd {
	text := m.journal.text()
	if text == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Second)
		defer cancel()
		return journalCopyResult{err: copyToClipboard(ctx, text)}
	}
}

func (m *teaModel) mouseLogs(msg tea.MouseMsg) bool {
	j := &m.journal
	press := msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && m.inScrollArea(msg)
	drag := j.dragging && (msg.Action == tea.MouseActionMotion && msg.Button == tea.MouseButtonLeft ||
		msg.Action == tea.MouseActionRelease && (msg.Button == tea.MouseButtonLeft || msg.Button == tea.MouseButtonNone))
	if (!press && !drag) || len(j.lines) == 0 || m.panel.Height == 0 {
		return false
	}
	heading, _ := m.panelLayout()
	top := len(heading)
	if msg.Action == tea.MouseActionMotion {
		switch {
		case msg.Y < top:
			m.panel.ScrollUp(1)
		case msg.Y >= top+m.panel.Height:
			m.panel.ScrollDown(1)
		}
	}
	row := m.panel.YOffset + min(max(msg.Y-top, 0), m.panel.Height-1)
	column := msg.X - terminalMargin(m.width)
	if row >= len(j.lines) {
		row = len(j.lines) - 1
		column = ansi.StringWidth(j.lines[row])
	}
	point := logPoint{row, logCellBoundary(j.lines[row], column)}
	if press {
		j.anchor, j.dragging = point, true
		j.notice = Notice{}
		m.resizePanel()
	}
	j.end = point
	if msg.Action == tea.MouseActionRelease {
		j.dragging = false
	}
	return true
}

func logCellBoundary(line string, target int) int {
	cells := 0
	graphemes := uniseg.NewGraphemes(ansi.Strip(line))
	for graphemes.Next() {
		width := graphemes.Width()
		if target < cells+width {
			break
		}
		cells += width
	}
	return cells
}
