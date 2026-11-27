package ui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"openwe/internal/profile"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func (m *teaModel) ruleGutter() int {
	if m.panel.Width >= 12 {
		return max(5, len(strconv.Itoa(strings.Count(string(m.draft), "\n")+1))+2)
	}
	return 0
}

func (m *teaModel) scrollDraftX(delta int) {
	width := max(1, m.panel.Width-m.ruleGutter())
	m.draftX = min(max(0, m.draftX+delta), max(0, m.draftColumns-width))
	m.renderDraft(false)
}

func (m *teaModel) refreshDraft() { m.renderDraft(true) }

func (m *teaModel) renderDraft(follow bool) {
	raw := strings.Split(string(m.draft), "\n")
	gutter := m.ruleGutter()
	width := max(1, m.panel.Width-gutter)
	m.draftColumns = 0
	for _, line := range raw {
		m.draftColumns = max(m.draftColumns, ansi.StringWidth(editorDisplay(line))+1)
	}
	m.draftX = min(m.draftX, max(0, m.draftColumns-width))

	cursorLine, offset := 0, 0
	for number, line := range raw {
		runes := []rune(line)
		pos := m.draftCursor - offset
		if pos >= 0 && pos <= len(runes) {
			cursorLine = number
			if follow {
				cell := ansi.StringWidth(editorDisplay(string(runes[:pos])))
				if cell < m.draftX {
					m.draftX = cell
				} else if cell >= m.draftX+width {
					m.draftX = cell - width + 1
				}
			}
			break
		}
		offset += len(runes) + 1
	}

	lines := make([]string, len(raw))
	offset = 0
	for number, line := range raw {
		invalid := m.ruleErrorLine == number+1
		painted := m.paintRule(line, offset, invalid)
		part := ansi.Cut(painted, m.draftX, m.draftX+width)
		offset += utf8.RuneCountInString(line) + 1
		if gutter > 0 {
			prefix := fmt.Sprintf("%-*d  ", gutter-2, number+1)
			if invalid {
				prefix = m.theme.status("failed", fmt.Sprintf("%-*d! ", gutter-2, number+1))
			} else {
				prefix = m.theme.subdued(prefix)
			}
			part = prefix + part
		}
		lines[number] = part
	}
	m.panel.SetContent(strings.Join(lines, "\n"))
	if follow && m.panel.Height > 0 {
		if cursorLine < m.panel.YOffset {
			m.panel.SetYOffset(cursorLine)
		} else if cursorLine >= m.panel.YOffset+m.panel.Height {
			m.panel.SetYOffset(cursorLine - m.panel.Height + 1)
		}
	}
}

func editorDisplay(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r == '\ufeff' {
			return ' '
		}
		if unicode.IsControl(r) {
			return '�'
		}
		return r
	}, text)
}

func (m *teaModel) paintRule(line string, offset int, invalid bool) string {
	body, _, _ := strings.Cut(line, "#")
	rule := strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	begin := utf8.RuneCountInString(body[:len(body)-len(strings.TrimLeftFunc(body, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\ufeff'
	}))])
	end := begin + utf8.RuneCountInString(rule)
	commentAt := utf8.RuneCountInString(body)
	prefixEnd := begin
	if strings.HasPrefix(strings.ToLower(rule), "domain:") {
		prefixEnd += len("domain:")
	}
	valueColor := ""
	switch profile.ClassifyRoute(rule) {
	case profile.RouteDomain:
		valueColor = m.ruleColor("#9BD9C1", "#146B50")
	case profile.RouteAddress:
		valueColor = m.ruleColor("#9BC7EE", "#225F9B")
	default:
		valueColor = m.ruleColor("#F2A1AA", "#B23855")
	}
	commentColor := m.ruleColor("#81899A", "#646C7B")
	prefixColor := m.ruleColor("#C2B0F6", "#7054BF")
	selectionLow, selectionHigh := min(m.draftCursor, m.draftAnchor), max(m.draftCursor, m.draftAnchor)
	runes := []rune(editorDisplay(line))
	lineLength := len(runes)
	if m.draftCursor == offset+lineLength {
		runes = append(runes, ' ')
	}
	var result strings.Builder
	last := ""
	for i, r := range runes {
		color := ""
		switch {
		case i >= commentAt && i < lineLength:
			color = commentColor
		case i >= begin && i < prefixEnd:
			color = prefixColor
		case i >= begin && i < end:
			color = valueColor
		}
		style := ""
		if color != "" && m.theme.colors != termenv.Ascii {
			style = m.theme.colors.Color(color).Sequence(false)
		}
		if invalid && m.theme.colors != termenv.Ascii {
			style += ";" + m.theme.colors.Color(m.ruleColor("#422c37", "#f8e3e9")).Sequence(true)
		}
		if m.selecting && offset+i >= selectionLow && offset+i < selectionHigh && i < lineLength {
			style += ";7"
		} else if offset+i == m.draftCursor {
			style += ";4"
		}
		if style != last {
			if last != "" {
				result.WriteString(Reset)
			}
			if style != "" {
				result.WriteString("\x1b[" + strings.TrimPrefix(style, ";") + "m")
			}
			last = style
		}
		result.WriteRune(r)
	}
	if last != "" {
		result.WriteString(Reset)
	}
	return result.String()
}

func (m *teaModel) ruleColor(dark, light string) string {
	if m.theme.light {
		dark = light
	}
	return dark
}
