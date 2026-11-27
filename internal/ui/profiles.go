package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"openwe/internal/app"
	"openwe/internal/profile"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type profileSource interface {
	ProfileRows() []app.ProfileRow
	PreferredProfileName() string
	EditProfiles([]profile.Entry) (int, error)
	SelectProfile(context.Context, string) (string, error)
	RenameProfile(string, string) error
	DeleteProfile(string) error
}

type profilePanel struct {
	page, origin, notice string
	problem, failedID    string
	focus, cursor        int
	text                 []rune
	nodes                []profile.ImportedNode
	checked              []bool
	rows                 []int
	pending              bool
	target               app.ProfileRow
}

type profileResult struct {
	next, notice string
	err          error
	focus        int
	nodes        []profile.ImportedNode
}

func (m *teaModel) openProfiles(origin string) {
	source, ok := m.feed.(profileSource)
	if !ok {
		m.notice = "Список профилей недоступен."
		return
	}
	focus := slices.IndexFunc(source.ProfileRows(), func(row app.ProfileRow) bool {
		if m.switchingProfile != "" {
			return row.ID == m.switchingProfile
		}
		return row.Selected
	})
	m.profiles = profilePanel{page: "list", origin: origin, focus: max(0, focus), pending: m.switchingProfile != ""}
	m.screen = "profiles"
	m.panel.GotoTop()
	m.refreshProfiles(true)
}

func (m *teaModel) leaveProfiles() {
	p := &m.profiles
	if p.pending && m.switchingProfile == "" {
		return
	}
	old := p.page
	p.notice, p.problem = "", ""
	switch old {
	case "list":
		m.screen = p.origin
		m.profiles = profilePanel{}
		m.resizePanel()
		if m.screen == "puff" {
			m.puffOptions = m.puffSettings()
			m.refreshPuff()
		}
		m.panel.GotoTop()
		return
	case "review":
		p.page = "import"
		p.nodes, p.checked = nil, nil
	default:
		p.page = "list"
		p.text, p.cursor = nil, 0
	}
	m.refreshProfiles(true)
}

func (m *teaModel) profileChrome() ([]string, []string) {
	p := &m.profiles
	title, footer := "Профили", "↑↓ Выбор · Enter Выбрать · A Добавить · R Имя · Del Удалить"
	switch p.page {
	case "import":
		title, footer = "Добавление профиля", "⌘/Ctrl+V Вставить · Enter Добавить · Esc Назад"
	case "review":
		title, footer = "Импорт профилей", "↑↓ Выбор · Space Отметить · A Все · Enter Добавить"
	case "rename":
		title, footer = "Переименование", "Enter Сохранить · Esc Отмена"
	}
	if m.contentWidth() < 65 {
		switch p.page {
		case "list":
			footer = "↑↓ Выбор · Enter · A · R · Del"
		case "import":
			footer = "Ctrl/⌘+V · Enter · Esc Назад"
		case "review":
			footer = "↑↓ · Space · A Все · Enter Добавить"
		}
	}
	notice := Notice{message: strings.TrimSpace(safeDisplay(p.notice)), lined: true}
	if p.problem != "" {
		notice.message, notice.failed = profileErrorText(p.problem), true
	}
	return m.panelChrome([]string{m.screenTitle(title), m.rule()}, notice.rows(m.contentWidth(), m.theme, false), footer)
}

func profileErrorText(message string) string {
	message = strings.TrimSpace(safeDisplay(message))
	first, length := utf8.DecodeRuneInString(message)
	if length == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + message[length:]
}

func (m *teaModel) profileLine(text string, focused bool) string {
	if focused {
		return m.theme.selected(padLabel(text, m.contentWidth()), "#e1e2e9", "#282c36")
	}
	return text
}

func (m *teaModel) profileColumns(status, name, kind, latency string, focused bool) string {
	width := m.contentWidth()
	marker := ""
	if status != "" {
		marker = stateMarker(statusText(status), m.theme.colors)
	}
	// Reserve the same gutter for the heading and each status marker.
	prefix := padLabel(marker, 3)
	latencyWidth := 15
	if width < 35 {
		latencyWidth = max(1, width/3)
		kind = ""
	} else if width < 55 {
		kind = padLabel(kind, 9)
	} else {
		kind = padLabel(kind, 14)
	}
	nameWidth := width - ansi.StringWidth(kind) - latencyWidth
	latency = padLabel(latency, latencyWidth)
	name = padLabel(name, max(0, nameWidth-ansi.StringWidth(prefix)))
	colored := status != "" && status != "disconnected"
	if focused {
		nameColor, nameLight := "#e1e2e9", "#282c36"
		if colored {
			nameColor, nameLight = statusColors(status)
		}
		markDark, markLight := statusColors(status)

		return m.theme.selected(prefix, markDark, markLight) + m.theme.selected(name, nameColor, nameLight) +
			m.theme.selected(kind, "#aeb2c0", "#666b77") + m.theme.selected(latency, "#aeb2c0", "#666b77")
	}
	if status != "" {
		prefix = m.theme.status(status, prefix)
	}
	if colored {
		name = m.theme.status(status, name)
	}
	return prefix + name + m.theme.subdued(kind) + m.theme.subdued(latency)
}

func profileImportRows(text []rune, cursor, width, height int) ([]string, int) {
	display := func(part []rune) string {
		return strings.Map(func(r rune) rune {
			if r == '\t' {
				return ' '
			}
			if unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, safeDisplay(string(part)))
	}
	before := display(text[:cursor]) + "│"
	caretRow := strings.Count(ansi.Hardwrap(before, width, true), "\n")
	lines := strings.Split(ansi.Hardwrap(before+display(text[cursor:]), width, true), "\n")
	first := max(0, caretRow-height+1)
	return lines[first:min(first+height, len(lines))], caretRow - first
}

func (m *teaModel) refreshProfiles(follow bool) {
	p := &m.profiles
	source := m.feed.(profileSource)
	width := m.contentWidth()
	heading, footer := m.profileChrome()
	m.panel.Height = max(0, m.height-len(heading)-len(footer))
	m.panel.Width = width
	p.rows = p.rows[:0]
	var lines []string
	focus := -1
	switch p.page {
	case "list":
		rows := source.ProfileRows()
		p.focus = min(p.focus, len(rows))
		lines = append(lines, m.theme.subdued(ansi.Strip(m.profileColumns("", "Профиль", "Тип", "Задержка", false))))
		for i, row := range rows {
			status := row.State
			switch {
			case row.Active:
				status = "connected"
			case row.Waiting:
				status = "waiting-vpn"
			case row.ID == m.switchingProfile && m.switchingProfile != "":
				status = "connecting"
			case row.ID == p.failedID && p.failedID != "":
				status = "error"
			case status == "":
				status = "disconnected"
			}
			latency := "—"
			if row.Active && row.Latency > 0 {
				latency = fmt.Sprintf("%d мс", max(1, row.Latency.Round(time.Millisecond).Milliseconds()))
			}
			p.rows = append(p.rows, len(lines))
			lines = append(lines, m.profileColumns(status, row.Name, row.Type, latency, i == p.focus))
		}
		lines = append(lines, "")
		p.rows = append(p.rows, len(lines))
		if p.focus == len(rows) {
			lines = append(lines, m.profileLine("+  Добавить профиль", true))
		} else {
			lines = append(lines, m.theme.accent("+  Добавить профиль"))
		}
		focus = p.rows[p.focus]
	case "import", "rename":
		label := "Вставьте ссылку VLESS или JSON."
		if p.page == "rename" {
			label = "Название профиля"
		}
		lines = append(lines, wrapCells(label, width)...)
		lines = append(lines, "")
		fieldWidth := width
		border := width >= 28 && m.height >= 13
		if border {
			fieldWidth -= 4
			lines = append(lines, m.theme.divider("┌"+strings.Repeat("─", width-2)+"┐"))
		}
		cursor := p.cursor
		fieldRows, caretRow := []string{""}, 0
		if p.page == "import" {
			height := min(5, max(1, m.panel.Height-5))
			fieldRows, caretRow = profileImportRows(p.text, cursor, fieldWidth, height)
		} else {
			before, after := profile.SafeName(string(p.text[:cursor])), profile.SafeName(string(p.text[cursor:]))
			columns := ansi.StringWidth(before)
			if columns >= fieldWidth {
				before = ansi.Cut(before, columns-fieldWidth+1, columns)
			}
			fieldRows[0] = before + "│" + after
		}
		focus = len(lines) + caretRow
		for _, field := range fieldRows {
			line := padLabel(field, fieldWidth)
			if len(p.text) == 0 {
				placeholder := ""
				if p.page == "import" {
					placeholder = " vless://… или путь к .json"
				}
				line = m.theme.accent("│") + m.theme.subdued(padLabel(placeholder, fieldWidth-1))
			}
			if border {
				line = m.theme.divider("│ ") + line + m.theme.divider(" │")
			}
			lines = append(lines, line)
		}
		if border {
			lines = append(lines, m.theme.divider("└"+strings.Repeat("─", width-2)+"┘"))
		}

	case "review":
		skipped := 0
		for _, node := range p.nodes {
			if node.Problem != "" {
				skipped++
			}
		}
		lines = append(lines, m.theme.accent(fmt.Sprintf("Найдено: %d · Пропущено: %d", len(p.nodes), skipped)))
		lines = append(lines, wrapCells("Импортируются только профили. Правила и настройки сети остаются общими.", width)...)
		lines = append(lines, "")
		count := 0
		for i, node := range p.nodes {
			mark, name := "[ ] ", node.Entry.Name
			if node.Problem != "" {
				mark, name = "[-] ", fmt.Sprintf("Узел %d", i+1)
			} else if p.checked[i] {
				mark = "[x] "
				count++
			}
			p.rows = append(p.rows, len(lines))
			lines = append(lines, m.profileLine(mark+name, p.focus == i))
			if node.Problem != "" {
				for _, line := range wrapCells("  "+profileErrorText(node.Problem), width) {
					lines = append(lines, m.theme.subdued(line))
				}
			}
		}
		lines = append(lines, "", m.theme.accent(fmt.Sprintf("Выбрано: %d", count)))
		focus = p.rows[p.focus]
	}
	m.panel.SetContent(strings.Join(lines, "\n"))
	if follow && focus >= 0 && m.panel.Height > 0 {
		if focus < m.panel.YOffset {
			m.panel.SetYOffset(focus)
		} else if focus >= m.panel.YOffset+m.panel.Height {
			m.panel.SetYOffset(focus - m.panel.Height + 1)
		}
	}
}

func (m *teaModel) profileJob(message string, run func(profileSource) profileResult) tea.Cmd {
	m.profiles.pending, m.profiles.notice, m.profiles.problem = true, message, ""
	m.refreshProfiles(true)
	source := m.feed.(profileSource)
	return func() tea.Msg { return run(source) }
}

func (m *teaModel) profileImport() tea.Cmd {
	input := string(m.profiles.text)
	return m.profileJob("Проверка профиля…", func(source profileSource) profileResult {
		nodes, err := profile.ImportVLESS(input)
		if err != nil {
			return profileResult{err: err}
		}
		if len(nodes) > 1 {
			return profileResult{next: "review", nodes: nodes}
		}
		if nodes[0].Problem != "" {
			return profileResult{err: errors.New(nodes[0].Problem)}
		}
		return saveImported(source, []profile.Entry{nodes[0].Entry})
	})
}

func saveImported(source profileSource, entries []profile.Entry) profileResult {
	count, err := source.EditProfiles(entries)
	if err != nil {
		return profileResult{err: err}
	}
	return profileResult{next: "list", notice: fmt.Sprintf("Добавлено профилей: %d.", count), focus: len(source.ProfileRows()) - 1}
}

func (m *teaModel) profileSelection(id string) tea.Cmd {
	m.profiles.failedID = ""
	m.refreshState(time.Now())
	if m.state == "connected" && !m.profiles.target.Active {
		m.switchingProfile = id
	}
	focus := m.profiles.focus
	return m.profileJob("", func(source profileSource) profileResult {
		notice, err := source.SelectProfile(m.ctx, id)
		if err != nil {
			return profileResult{next: "list", err: err, focus: focus}
		}
		return profileResult{next: "list", notice: notice, focus: focus}
	})
}

func (m *teaModel) profileDeletion(id string) tea.Cmd {
	focus := m.profiles.focus
	return m.profileJob("Удаление профиля…", func(source profileSource) profileResult {
		if err := source.DeleteProfile(id); err != nil {
			return profileResult{next: "list", err: err, focus: focus}
		}
		return profileResult{next: "list", notice: "Профиль удалён.", focus: max(0, focus-1)}
	})
}

func (m *teaModel) profileKey(msg tea.KeyMsg) tea.Cmd {
	p := &m.profiles
	if p.pending {
		return nil
	}
	key := msg.String()
	if key == "esc" {
		m.leaveProfiles()
		return nil
	}
	if key == "pgup" || key == "pgdown" {
		if key == "pgup" {
			m.panel.PageUp()
		} else {
			m.panel.PageDown()
		}
		return nil
	}
	source := m.feed.(profileSource)
	switch p.page {
	case "list":
		rows := source.ProfileRows()
		p.focus = min(p.focus, len(rows))
		switch strings.ToLower(key) {
		case "up":
			p.focus = (p.focus + len(rows)) % (len(rows) + 1)
		case "down":
			p.focus = (p.focus + 1) % (len(rows) + 1)
		case "home":
			p.focus = 0
		case "end":
			p.focus = len(rows)
		}
		switch {
		case strings.EqualFold(key, "a") || key == "enter" && p.focus == len(rows):
			p.page, p.text, p.cursor, p.problem = "import", nil, 0, ""
		case p.focus < len(rows):
			p.target = rows[p.focus]
			switch strings.ToLower(key) {
			case "enter":
				if p.target.Selected && (p.target.Active || p.target.Waiting || m.state != "connected" && m.state != "waiting-vpn") {
					p.notice, p.problem = "Этот профиль уже выбран.", ""
					m.refreshProfiles(true)
					return nil
				}
				return m.profileSelection(p.target.ID)
			case "r", "delete", "backspace":
				if p.target.Builtin {
					p.notice, p.problem = "", "Встроенный профиль защищён."
					m.refreshProfiles(true)
					return nil
				}
				if key == "r" || key == "R" {
					p.page, p.text, p.problem = "rename", []rune(p.target.Name), ""
					p.cursor = len(p.text)
				} else if p.target.Selected || p.target.Active || p.target.Waiting {
					p.notice, p.problem = "", "Сначала выберите другой профиль."
					m.refreshProfiles(true)
					return nil
				} else {
					return m.profileDeletion(p.target.ID)
				}
			}
		}
	case "import", "rename":
		if key == "enter" {
			if p.page == "import" {
				return m.profileImport()
			}
			name, id, focus := string(p.text), p.target.ID, p.focus
			return m.profileJob("Сохранение имени…", func(source profileSource) profileResult {
				if err := source.RenameProfile(id, name); err != nil {
					return profileResult{err: err}
				}
				return profileResult{next: "list", notice: "Название сохранено.", focus: focus}
			})
		}
		if !msg.Paste && msg.Type == tea.KeyCtrlU {
			p.text, p.cursor, p.problem = nil, 0, ""
		}
		limit := profile.MaxImportSize
		if p.page == "rename" {
			limit = 256
		}
		if len(msg.Runes) <= limit && len(string(p.text))+len(string(msg.Runes)) <= limit {
			before := string(p.text)
			editText(&p.text, &p.cursor, msg, p.page == "import")
			if string(p.text) != before {
				p.problem = ""
			}
		}
	case "review":
		switch strings.ToLower(key) {
		case "up":
			p.focus = (p.focus + len(p.nodes) - 1) % len(p.nodes)
		case "down":
			p.focus = (p.focus + 1) % len(p.nodes)
		case " ":
			if p.nodes[p.focus].Problem == "" {
				p.checked[p.focus] = !p.checked[p.focus]
			}
		case "a":
			all := true
			for i, node := range p.nodes {
				if node.Problem == "" && !p.checked[i] {
					all = false
				}
			}
			for i, node := range p.nodes {
				p.checked[i] = node.Problem == "" && !all
			}
		case "enter":
			var entries []profile.Entry
			for i, selected := range p.checked {
				if selected {
					entries = append(entries, p.nodes[i].Entry)
				}
			}
			if len(entries) == 0 {
				p.notice, p.problem = "", "Выберите хотя бы один профиль."
				m.refreshProfiles(true)
				return nil
			}
			return m.profileJob("Сохранение профилей…", func(source profileSource) profileResult {
				return saveImported(source, entries)
			})
		}
	}
	p.notice = ""
	m.refreshProfiles(true)
	return nil
}

func (m *teaModel) applyProfileResult(result profileResult) {
	p := &m.profiles
	p.pending, p.notice, p.problem = false, result.notice, ""
	if result.err != nil {
		p.problem = result.err.Error()
	}
	if result.next != "" {
		p.page, p.focus = result.next, result.focus
		if p.page == "review" {
			p.nodes = result.nodes
			p.checked = make([]bool, len(p.nodes))
			for i, node := range p.nodes {
				p.checked[i] = node.Problem == ""
			}
		} else {
			p.text, p.nodes, p.checked, p.cursor = nil, nil, nil, 0
		}
		m.panel.GotoTop()
	}
	m.refreshState(time.Now())
	m.refreshProfiles(true)
}

func (m *teaModel) profileMouse(msg tea.MouseMsg) tea.Cmd {
	p := &m.profiles
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return nil
	}
	if msg.Y == 0 && msg.X >= max(0, m.width-11) {
		m.leaveProfiles()
		return nil
	}
	if p.pending {
		return nil
	}
	heading, footer := m.profileChrome()
	if msg.Y >= len(heading)+m.panel.Height && p.page == "list" {
		row := msg.Y - len(heading) - m.panel.Height
		footerStart := len(footer) - len(m.footer("", ""))
		if m.height >= 4 {
			footerStart++
		}
		if row != footerStart {
			return nil
		}
		line := ansi.Strip(footer[row])
		for _, action := range []struct {
			label, compact string
			key            tea.KeyMsg
		}{
			{"Enter Выбрать", "Enter", tea.KeyMsg{Type: tea.KeyEnter}},
			{"A Добавить", "A", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}}},
			{"R Имя", "R", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}},
			{"Del Удалить", "Del", tea.KeyMsg{Type: tea.KeyDelete}},
		} {
			label := action.label
			if m.contentWidth() < 65 {
				label = action.compact
			}
			if offset := strings.Index(" · "+line+" · ", " · "+label+" · "); offset >= 0 {
				x := msg.X - terminalMargin(m.width) - ansi.StringWidth(line[:offset])
				if x >= 0 && x < ansi.StringWidth(label) {
					return m.profileKey(action.key)
				}
			}
		}
	}
	if !m.inScrollArea(msg) {
		return nil
	}
	pos := msg.Y - len(heading) + m.panel.YOffset
	if row := slices.Index(p.rows, pos); row >= 0 {
		switch p.page {
		case "list":
			p.focus = row
			if row == len(p.rows)-1 {
				return m.profileKey(tea.KeyMsg{Type: tea.KeyEnter})
			}
		case "review":
			p.focus = row
			return m.profileKey(tea.KeyMsg{Type: tea.KeySpace})
		}
		p.notice = ""
		m.refreshProfiles(true)
	}
	return nil
}
