package ui

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/release"

	bubblesviewport "github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type rulesEditor interface {
	LoadRulesDraft() (string, error)
	SaveRulesDraft(string) error
}

type tickMsg time.Time
type commandMsg struct {
	text string
	exit bool
}

type teaModel struct {
	lastLogError                  int
	journal                       journalSelection
	ctx                           context.Context
	handle                        Handler
	feed                          StatusFeed
	screen, state, notice         string
	detail, phrase                string
	previousPhrases               map[string]string
	puffPhrases                   puffPhraseSet
	theme                         dashboardTheme
	animation, phrases, autoLight bool
	frame                         int
	reactionUntil                 time.Time
	menuOpen                      bool
	menuIndex                     int
	lastExitEscape                time.Time
	puffSelected                  int
	puffOptions                   []puffOption
	puffMessage                   string
	puffBusy                      bool
	puffPendingRoute              string
	profiles                      profilePanel
	switchingProfile              string
	profileFeedback               Notice
	update                        updatePanel
	width, height                 int
	panel                         bubblesviewport.Model
	input                         []rune
	cursor                        int
	history                       []string
	historyIndex                  int
	busy                          bool
	draft                         []rune
	draftCursor                   int
	draftX                        int
	draftColumns                  int
	draftAnchor                   int
	draftDragging                 bool
	draftLineDrag                 bool
	draftDragStart                int
	draftDragEnd                  int
	selecting                     bool
	draftLoaded                   bool
	ruleErrorLine                 int
	saved                         string
}

func runTea(ctx context.Context, handle Handler, feed StatusFeed) error {
	return runTeaModel(newTeaModel(ctx, handle, feed))
}

func newTeaModel(ctx context.Context, handle Handler, feed StatusFeed) *teaModel {
	state, detail := feed.ConnectionStatus()
	theme := ""
	if prefs, ok := feed.(interface{ UIOptions() (string, bool, bool) }); ok {
		theme, _, _ = prefs.UIOptions()
	}
	m := &teaModel{ctx: ctx, handle: handle, feed: feed, state: state, detail: detail,
		width: 80, height: 24, panel: bubblesviewport.New(78, 20), frame: -1,
		autoLight: theme != "light" && theme != "dark" && !lipgloss.HasDarkBackground(),
		theme:     dashboardTheme{colors: terminalColors()}}
	m.update.client = release.Configured()
	m.puffPhrases = loadUserPuffPhrases()
	m.choosePhrase(state)
	m.updatePreferences()
	return m
}

func runTeaModel(m *teaModel) error {
	ctx := m.ctx
	options := []tea.ProgramOption{tea.WithContext(ctx), tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus()}
	if runtime.GOOS == "windows" {
		// The parent context already handles Ctrl+C. Keep the system's default
		// handling of window close events.
		options = append(options, tea.WithoutSignalHandler())
	}
	_, err := tea.NewProgram(m, options...).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (m *teaModel) tick() tea.Cmd {
	delay := 400 * time.Millisecond
	if m.animation && (m.state == "preparing" || m.state == "connecting" || m.state == "disconnecting" || !m.reactionUntil.IsZero()) {
		delay = 200 * time.Millisecond
	}
	return tea.Tick(delay, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *teaModel) Init() tea.Cmd {
	hidePlatformCursor()
	return tea.Batch(m.tick(), m.checkUpdate(false))
}

func (m *teaModel) command(line string) tea.Cmd {
	if m.busy {
		return nil
	}
	m.busy = true
	return func() tea.Msg {
		text, exit := m.handle(m.ctx, line)
		return commandMsg{text, exit}
	}
}

func (m *teaModel) resizePanel() {
	heading, footer := m.panelLayout()
	m.panel.Height = max(0, m.height-len(heading)-len(footer))
}

func (m *teaModel) refreshLogs() {
	atBottom := m.panel.AtBottom()
	m.lastLogError, m.journal.lastErrorEnd = -1, -1
	var lines []string
	if source, ok := m.feed.(interface{ LogEvents() []core.ServiceEvent }); ok {
		events := source.LogEvents()
		for i, event := range events {
			if i > 0 && mirroredFailure(events[i-1], event) {
				continue
			}
			if event.Level == "ERR" {
				m.lastLogError = len(lines)
			}
			lines = append(lines, m.logRows(event)...)
			if event.Level == "ERR" {
				m.journal.lastErrorEnd = len(lines) - 1
			}
		}
	} else {
		text, _ := m.handle(m.ctx, "/logs")
		for _, line := range strings.Split(strings.TrimRight(safeDisplay(text), "\n"), "\n") {
			lines = append(lines, strings.Split(ansi.Wrap(line, max(1, m.panel.Width), ""), "\n")...)
		}
	}
	previous := m.journal.lines
	if len(lines) < len(previous) || !slices.Equal(lines[:len(previous)], previous) {
		m.journal.anchor, m.journal.end, m.journal.dragging = logPoint{}, logPoint{}, false
	}
	m.journal.lines = lines
	m.panel.SetContent(strings.Join(lines, "\n"))
	if atBottom && !m.journal.dragging && m.journal.anchor == m.journal.end {
		m.panel.GotoBottom()
	}
}

func (m *teaModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.FocusMsg:
		hidePlatformCursor()
	case tea.WindowSizeMsg:
		hidePlatformCursor()
		changed := m.width != msg.Width || m.height != msg.Height
		m.width, m.height = msg.Width, msg.Height
		m.panel.Width = max(1, m.contentWidth())
		m.resizePanel()
		if m.screen == "logs" {
			m.refreshLogs()
		}
		if m.screen == "rules" {
			m.renderDraft(false)
		}
		if m.screen == "puff" {
			m.refreshPuff()
		}
		if m.screen == "profiles" {
			m.refreshProfiles(true)
		}
		if changed {
			return m, tea.ClearScreen
		}
	case tickMsg:
		hidePlatformCursor()
		previous := m.state
		m.refreshState(time.Time(msg))
		if m.screen == "puff" && m.state != previous {
			m.puffOptions = m.puffSettings()
			m.refreshPuff()
		}
		if m.screen == "logs" {
			m.refreshLogs()
		}
		if m.screen == "profiles" && m.profiles.page == "list" {
			m.refreshProfiles(false)
		}
		return m, m.tick()
	case updateResult:
		manual := m.update.manual
		m.update.checking, m.update.manual = false, false
		if !manual && !m.autoUpdateCheckEnabled() {
			return m, nil
		}
		if msg.err == nil {
			m.update.found = msg.release
		} else if !manual {
			if logger, ok := m.feed.(interface{ RecordUpdateCheckFailure(error) }); ok {
				logger.RecordUpdateCheckFailure(msg.err)
			}
		}
		if manual {
			if msg.err != nil {
				m.update.message = msg.err.Error() + "."
			} else {
				m.update.message = ""
			}
		}
	case updateInstalled:
		m.update.installing = false
		if msg.err != nil {
			m.update.message = msg.err.Error()
		} else {
			m.update.found = nil
			m.update.installed = true
			m.update.message = "Обновление установлено. Перезапустите Openwe."
		}
	case profileResult:
		switching := m.switchingProfile != ""
		if switching && m.screen == "profiles" && msg.err != nil {
			m.profiles.failedID = m.switchingProfile
		}
		m.switchingProfile = ""
		if m.screen == "profiles" {
			m.applyProfileResult(msg)
		} else if switching {
			m.refreshState(time.Now())
			m.profileFeedback = Notice{message: msg.notice, lined: true}
			if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
				m.profileFeedback.message, m.profileFeedback.failed = profileErrorText(msg.err.Error()), true
			}
			if m.screen == "puff" {
				m.puffOptions = m.puffSettings()
				m.refreshPuff()
			}
		}
	case commandMsg:
		m.busy = false
		m.updatePreferences()
		if msg.exit {
			return m, tea.Quit
		}
		if text := strings.TrimSpace(msg.text); text != "" {
			m.notice = text
		}
	case puffSettingResult:
		m.puffBusy, m.puffPendingRoute = false, ""
		m.updatePreferences()
		if msg.err != nil {
			m.puffMessage = msg.err.Error()
		}
		if m.screen == "puff" {
			m.puffOptions = m.puffSettings()
			m.refreshPuff()
		}
	case journalCopyResult:
		if m.screen == "logs" {
			m.journal.notice = Notice{message: "Скопировано.", lined: true}
			if msg.err != nil {
				m.journal.notice = Notice{message: "Не удалось скопировать журнал.", lined: true, failed: true}
			}
			m.resizePanel()
		}
	case tea.MouseMsg:
		m.lastExitEscape = time.Time{}
		if tea.MouseEvent(msg).IsWheel() {
			m.scrollScreen(msg)
			return m, nil
		}
		if (m.screen == "rules" && m.mouseRules(msg)) || (m.screen == "logs" && m.mouseLogs(msg)) {
			return m, nil
		}
		if m.screen == "profiles" {
			return m, m.profileMouse(msg)
		}
		if m.screen != "" && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if msg.Y == 0 && msg.X >= max(0, m.width-11) {
				m.leaveScreen()
				return m, nil
			}
			if m.screen == "puff" && m.inScrollArea(msg) {
				heading, _ := m.panelLayout()
				for i, opt := range m.puffOptions {
					if opt.available && opt.row == msg.Y-len(heading)+m.panel.YOffset {
						m.puffSelected = i
						m.refreshPuff()
						return m, m.togglePuff()
					}
				}
			}
		}
		if m.screen == "" && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			layout := m.header()
			if msg.Y == layout.statusY && msg.X >= layout.statusX &&
				msg.X < min(m.width, layout.statusX+layout.statusWidth) {
				switch m.state {
				case "connected", "waiting-vpn":
					return m, m.command("/disconnect")
				case "disconnected", "failed", "error":
					return m, m.command("/connect")
				}
			}
			rows, menuY, first, visible := m.dashboard()
			margin := terminalMargin(m.width)
			if statusText(m.state) == "failed" && msg.Y >= 0 && msg.Y < len(rows)-1 && msg.X >= margin {
				if action := recoveryClick(rows[msg.Y], msg.X-margin); action != "" {
					return m, m.executeCommand(action)
				}
			}
			if visible > 0 && msg.Y >= menuY && msg.Y < menuY+visible && msg.X > margin && msg.X < margin+m.menuWidth()-1 {
				return m, m.executeCommand(m.menuChoices()[first+msg.Y-menuY].Name)
			}
		}
	case tea.KeyMsg:
		// The Windows console can send a character event with no character
		// when a modifier or a lock key is pressed.
		if msg.Type == tea.KeyRunes && slices.Contains(msg.Runes, 0) {
			msg.Runes = []rune(strings.ReplaceAll(string(msg.Runes), "\x00", ""))
			if len(msg.Runes) == 0 {
				return m, nil
			}
		}
		key := msg.String()
		if key != "esc" || m.screen != "" || m.menuOpen || len(m.input) != 0 {
			m.lastExitEscape = time.Time{}
		}
		if m.screen == "" && !m.menuOpen && len(m.input) == 0 {
			if handled, cmd := m.updateKey(key); handled {
				m.lastExitEscape = time.Time{}
				return m, cmd
			}
		}
		switch key {
		case "ctrl+c":
			if m.screen == "logs" {
				if cmd := m.copyJournal(); cmd != nil {
					return m, cmd
				}
			}
			if m.screen == "profiles" && m.profiles.pending || m.update.installing {
				return m, nil
			}
			return m, tea.Quit
		case "esc":
			if m.screen == "profiles" {
				m.leaveProfiles()
				return m, nil
			}
			if m.screen != "" {
				m.leaveScreen()
				return m, nil
			}
			if !m.menuOpen && (m.notice != "" || m.profileFeedback.message != "") {
				m.notice, m.profileFeedback = "", Notice{}
				m.lastExitEscape = time.Time{}
				return m, nil
			}
			if !m.menuOpen && len(m.input) == 0 && !m.update.installing {
				now := time.Now()
				if now.Sub(m.lastExitEscape) <= 450*time.Millisecond {
					return m, tea.Quit
				}
				m.lastExitEscape = now
				return m, nil
			}
		}
		switch m.screen {
		case "rules":
			m.draftDragging = false
			return m, m.editRules(msg)
		case "puff":
			return m, m.puffKey(key)
		case "profiles":
			return m, m.profileKey(msg)
		case "":
			return m, m.editCommand(msg)
		case "logs":
			switch key {
			case "y":
				return m, m.copyJournal()
			case "e":
				if m.lastLogError >= 0 {
					m.panel.SetYOffset(m.lastLogError)
					end := m.journal.lastErrorEnd
					m.journal.anchor = logPoint{row: m.lastLogError}
					m.journal.end = logPoint{end, ansi.StringWidth(m.journal.lines[end])}
					m.journal.dragging = false
				}
				return m, nil
			case "home":
				m.panel.GotoTop()
				return m, nil
			case "end":
				m.panel.GotoBottom()
				return m, nil
			}
		}
	}
	if m.screen == "logs" {
		var cmd tea.Cmd
		m.panel, cmd = m.panel.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *teaModel) editCommand(msg tea.KeyMsg) tea.Cmd {
	// Dashboard commands start with '/'. Ignore text
	// emitted by terminals during a keyboard layout change on an empty line.
	if len(m.input) == 0 {
		switch msg.Type {
		case tea.KeySpace:
			return nil
		case tea.KeyRunes:
			if len(msg.Runes) == 0 || msg.Runes[0] != '/' {
				return nil
			}
		}
	}
	choices := m.menuChoices()
	selected := min(m.menuIndex, max(0, len(choices)-1))
	switch msg.String() {
	case "esc":
		m.menuOpen = false
	case "ctrl+d":
		if len(m.input) == 0 {
			return tea.Quit
		}
	case "up", "down":
		step := 1
		if msg.String() == "up" {
			step = -1
		}
		if len(choices) > 0 {
			m.menuIndex = (selected + step + len(choices)) % len(choices)
		} else if next := m.historyIndex + step; next >= 0 && next <= len(m.history) {
			m.historyIndex = next
			m.input = nil
			if next < len(m.history) {
				m.input = []rune(m.history[next])
			}
			m.cursor = len(m.input)
		}
	case "tab":
		if len(choices) > 0 {
			m.input = []rune(choices[selected].Name)
		} else if suffix := m.completionSuffix(); suffix != "" {
			m.input = append(m.input, []rune(suffix)...)
		}
		m.cursor = len(m.input)
		m.menuOpen = false
	case "enter":
		line := strings.TrimSpace(string(m.input))
		if len(choices) > 0 && !completeCommand(line) {
			line = choices[selected].Name
		}
		return m.executeCommand(line)
	default:
		if msg.Type != tea.KeyRunes || !strings.ContainsAny(string(msg.Runes), "\r\n") {
			before := string(m.input)
			editText(&m.input, &m.cursor, msg, false)
			if string(m.input) != before {
				m.menuOpen = strings.HasPrefix(string(m.input), "/")
				m.menuIndex = 0
			}
		}
	}
	return nil
}

func completeCommand(line string) bool {
	return line != "/" && (historyCommand(line) != "" || line == "/help")
}

func (m *teaModel) executeCommand(line string) tea.Cmd {
	if line == "" || m.update.installing || m.busy && line != "/puff" && line != "/logs" && line != "/help" {
		return nil
	}
	m.input, m.cursor, m.notice, m.profileFeedback = nil, 0, "", Notice{}
	if line != "/update" || !m.update.client.Available() {
		m.update.visible, m.update.confirmation, m.update.confirm = false, false, false
	}
	m.menuOpen, m.menuIndex = false, 0
	if known := historyCommand(line); known != "" && (len(m.history) == 0 || m.history[len(m.history)-1] != known) {
		m.history = append(m.history, known)
	}
	m.historyIndex = len(m.history)
	switch line {
	case app.ApplyRulesAction:
		m.notice = "Неизвестная команда."
	case "/disconnect":
		if state := statusText(m.state); state == "connected" || state == "connecting" || m.state == "waiting-vpn" {
			return m.command(line)
		}
	case "/":
		m.input, m.cursor, m.menuOpen = []rune{'/'}, 1, true
	case "/puff", "/help":
		m.screen = "puff"
		m.puffMessage, m.puffSelected = "", 0
		m.puffOptions = m.puffSettings()
		m.resizePanel()
		m.refreshPuff()
		m.panel.GotoTop()
	case "/profiles":
		m.openProfiles("")
	case "/update":
		if m.update.client.Available() {
			return m.openUpdate()
		}
		m.notice = "Неизвестная команда."
	case "/logs":
		m.screen = "logs"
		m.journal = journalSelection{}
		m.resizePanel()
		m.refreshLogs()
		m.panel.GotoBottom()
	case "/rules":
		editor, ok := m.feed.(rulesEditor)
		if !ok {
			return m.command(line)
		}
		if !m.draftLoaded || string(m.draft) == m.saved {
			text, err := editor.LoadRulesDraft()
			if err != nil {
				m.notice = err.Error()
				return nil
			}
			m.draft, m.saved, m.draftCursor = []rune(text), text, 0
			m.draftLoaded = true
			m.draftX = 0
			m.selecting = false
			m.ruleErrorLine = 0
		}
		m.screen = "rules"
		m.resizePanel()
		m.panel.GotoTop()
		m.refreshDraft()
	default:
		return m.command(line)
	}
	return nil
}

func editText(text *[]rune, cursor *int, msg tea.KeyMsg, multiline bool) {
	chars, pos := *text, *cursor
	start := pos
	for start > 0 && chars[start-1] != '\n' {
		start--
	}
	end := pos
	for end < len(chars) && chars[end] != '\n' {
		end++
	}
	var insert []rune
	switch msg.Type {
	case tea.KeyLeft:
		pos = max(0, pos-1)
	case tea.KeyRight:
		pos = min(len(chars), pos+1)
	case tea.KeyHome, tea.KeyCtrlA:
		pos = start
	case tea.KeyEnd, tea.KeyCtrlE:
		pos = end
	case tea.KeyUp:
		if start > 0 {
			previous := start - 1
			for previous > 0 && chars[previous-1] != '\n' {
				previous--
			}
			pos = min(start-1, previous+pos-start)
		}
	case tea.KeyDown:
		if end < len(chars) {
			next := end + 1
			for next < len(chars) && chars[next] != '\n' {
				next++
			}
			pos = min(next, end+1+pos-start)
		}
	case tea.KeyBackspace:
		if pos > 0 {
			chars = append(chars[:pos-1], chars[pos:]...)
			pos--
		}
	case tea.KeyDelete:
		if pos < len(chars) {
			chars = append(chars[:pos], chars[pos+1:]...)
		}
	case tea.KeyRunes:
		insert = msg.Runes
	case tea.KeySpace:
		insert = []rune{' '}
	case tea.KeyEnter:
		if multiline {
			insert = []rune{'\n'}
		}
	}
	if len(insert) > 0 {
		if multiline {
			insert = []rune(strings.ReplaceAll(strings.ReplaceAll(string(insert), "\r\n", "\n"), "\r", "\n"))
		}
		chars = append(append(append([]rune(nil), chars[:pos]...), insert...), chars[pos:]...)
		pos += len(insert)
	}
	*text, *cursor = chars, pos
}

func (m *teaModel) editRules(msg tea.KeyMsg) tea.Cmd {
	defer m.resizePanel()
	switch msg.String() {
	case "ctrl+s", "f5":
		if m.busy {
			return nil
		}
		text := string(m.draft)
		if err := m.feed.(rulesEditor).SaveRulesDraft(text); err != nil {
			m.notice = err.Error()
			m.ruleErrorLine = 0
			var lineError interface{ LineNumber() int }
			if errors.As(err, &lineError) {
				m.ruleErrorLine = lineError.LineNumber()
				m.draftCursor = 0
				for remaining := lineError.LineNumber() - 1; remaining > 0 && m.draftCursor < len(m.draft); remaining-- {
					for m.draftCursor < len(m.draft) && m.draft[m.draftCursor] != '\n' {
						m.draftCursor++
					}
					if m.draftCursor < len(m.draft) {
						m.draftCursor++
					}
				}
				m.selecting = false
				m.resizePanel()
				m.refreshDraft()
			}
			return nil
		}
		m.ruleErrorLine = 0
		m.saved = text
		m.notice = "Правила сохранены."
		m.refreshDraft()
		if m.fullWARP() {
			m.notice = "Сохранено. Правила не действуют в режиме «Всё через туннель»."
			return nil
		}
		if msg.String() == "f5" {
			return m.command(app.ApplyRulesAction)
		}
	case "pgup", "pgdown":
		m.selecting = false
		key := tea.KeyUp
		if msg.String() == "pgdown" {
			key = tea.KeyDown
		}
		for i := 0; i < m.panel.Height; i++ {
			editText(&m.draft, &m.draftCursor, tea.KeyMsg{Type: key}, true)
		}
	case "shift+left", "shift+right", "shift+up", "shift+down", "shift+home", "shift+end", "ctrl+a":
		if !m.selecting {
			m.draftAnchor, m.selecting = m.draftCursor, true
		}
		if msg.String() == "ctrl+a" {
			m.draftAnchor, m.draftCursor = 0, len(m.draft)
		} else {
			keys := map[string]tea.KeyType{"shift+left": tea.KeyLeft, "shift+right": tea.KeyRight, "shift+up": tea.KeyUp, "shift+down": tea.KeyDown, "shift+home": tea.KeyHome, "shift+end": tea.KeyEnd}
			editText(&m.draft, &m.draftCursor, tea.KeyMsg{Type: keys[msg.String()]}, true)
		}
	default:
		before := string(m.draft)
		if m.selecting && m.draftCursor != m.draftAnchor {
			start, end := min(m.draftCursor, m.draftAnchor), max(m.draftCursor, m.draftAnchor)
			switch msg.Type {
			case tea.KeyRunes, tea.KeySpace, tea.KeyEnter, tea.KeyBackspace, tea.KeyDelete:
				m.draft = append(m.draft[:start], m.draft[end:]...)
				m.draftCursor = start
				if msg.Type == tea.KeyBackspace || msg.Type == tea.KeyDelete {
					m.selecting = false
					m.clearRuleErrorAfterEdit(before)
					m.refreshDraft()
					return nil
				}
			}
		}
		m.selecting = false
		editText(&m.draft, &m.draftCursor, msg, true)
		m.clearRuleErrorAfterEdit(before)
	}
	m.refreshDraft()
	return nil
}

func (m *teaModel) clearRuleErrorAfterEdit(before string) {
	if m.ruleErrorLine > 0 && before != string(m.draft) {
		m.ruleErrorLine, m.notice = 0, ""
	}
}

func safeDisplay(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(text))
}

func (m *teaModel) fullWARP() bool {
	source, ok := m.feed.(interface{ UsesFullWARP() bool })
	return ok && source.UsesFullWARP()
}

func (m *teaModel) updatePreferences() {
	mode := "auto"
	m.animation, m.phrases = true, true
	if source, ok := m.feed.(interface{ UIOptions() (string, bool, bool) }); ok {
		mode, m.animation, m.phrases = source.UIOptions()
	}
	m.theme.light = mode == "light" || mode != "dark" && m.autoLight
}

func (m *teaModel) refreshState(now time.Time) {
	state, detail := m.feed.ConnectionStatus()
	m.detail = detail
	if state != m.state {
		if m.screen == "" {
			m.notice = ""
		}
		m.reactionUntil = time.Time{}
		if m.animation && (state == "connected" && m.state == "connecting" || statusText(state) == "failed") {
			m.reactionUntil = now.Add(190 * time.Millisecond)
		}
		if phraseState(state) != phraseState(m.state) {
			m.choosePhrase(state)
		}
		m.state, m.frame = state, -1
	}
	if m.animation && (m.state == "preparing" || m.state == "connecting" || m.state == "disconnecting") {
		if m.state == "disconnecting" {
			m.frame = min(9, m.frame+1)
		} else {
			m.frame = (m.frame + 1) % 10
		}
	} else {
		m.frame = -1
	}
	if !now.Before(m.reactionUntil) {
		m.reactionUntil = time.Time{}
	}
}

func (m *teaModel) header() dashboardLayout {
	phrase := ""
	if m.phrases {
		phrase = m.phrase
	}
	return layoutDashboard(m.width, m.height, m.theme, m.state, phrase,
		m.frame, m.animation && !m.reactionUntil.IsZero())
}
