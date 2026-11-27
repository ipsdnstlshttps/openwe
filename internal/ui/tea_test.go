package ui

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"openwe/internal/app"
	"openwe/internal/core"

	bubblesviewport "github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type testDashboardFeed struct {
	draft string
	full  bool
}

func (s *testDashboardFeed) UsesFullWARP() bool { return s.full }

func (*testDashboardFeed) ConnectionStatus() (string, string) { return "preparing", "" }
func (s *testDashboardFeed) LoadRulesDraft() (string, error)  { return s.draft, nil }
func (s *testDashboardFeed) SaveRulesDraft(text string) error {
	s.draft = text
	return nil
}

func TestDashboardRulesDraft(t *testing.T) {
	feed := &testDashboardFeed{draft: "# old\nold.example\n"}
	var applied string
	m := &teaModel{
		ctx: context.Background(), feed: feed, width: 80, height: 24,
		panel: bubblesviewport.New(78, 20),
		handle: func(_ context.Context, line string) (string, bool) {
			applied = line
			return "", false
		},
	}
	m.Update(tickMsg(time.Now()))
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Openwe · processing") || strings.Contains(view, "Xray") || strings.Contains(view, AppVersion) {
		t.Fatalf("unexpected dashboard: %q", view)
	}
	m.input, m.cursor = []rune("/rules"), len("/rules")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("# new\r\nnew.example\r\n"), Paste: true})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(feed.draft, "new.example") {
		t.Fatal("leaving editor saved a draft")
	}
	m.input, m.cursor = []rune("/rules"), len("/rules")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_, apply := m.Update(tea.KeyMsg{Type: tea.KeyF5})
	if apply == nil || feed.draft != "# new\nnew.example\n" {
		t.Fatalf("save and apply did not preserve edited draft: %q", feed.draft)
	}
	apply()
	if applied != app.ApplyRulesAction {
		t.Fatalf("applied %q", applied)
	}
}

func TestDashboardStatusClick(t *testing.T) {
	for state, want := range map[string]string{"connected": "/disconnect", "disconnected": "/connect", "error": "/connect", "preparing": ""} {
		m := &teaModel{ctx: context.Background(), width: 80, height: 24, state: state}
		var got string
		m.handle = func(_ context.Context, line string) (string, bool) {
			got = line
			return "", false
		}
		header := m.header()
		_, cmd := m.Update(tea.MouseMsg{X: header.statusX + header.statusWidth - 1, Y: header.statusY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if cmd != nil {
			cmd()
		}
		if got != want {
			t.Errorf("%s: click sent %q, want %q", state, got, want)
		}
	}
}

func TestPuffGeometryAndFallback(t *testing.T) {
	for _, profile := range []termenv.Profile{termenv.TrueColor, termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
		for _, state := range []string{"processing", "connecting", "connected", "disconnecting", "disconnected", "failed"} {
			rows := puffRows(state, 2, true, profile)
			if len(rows) != 6 || !strings.HasPrefix(rows[0], "  ") {
				t.Fatalf("%s: invalid sprite geometry", state)
			}
			for _, row := range rows {
				if ansi.StringWidth(row) != 14 || strings.TrimSpace(ansi.Strip(row)) != "" {
					t.Fatalf("invalid cells: %q", row)
				}
			}
		}
	}
}

func TestNarrowDashboardMenuAndPuff(t *testing.T) {
	m := &teaModel{width: 24, height: 6, state: "connected", frame: -1, theme: dashboardTheme{colors: termenv.TrueColor}}
	m.editCommand(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if choices := m.menuChoices(); len(choices) == 0 || choices[0].Name != "/disconnect" {
		t.Fatal("menu is missing the primary action")
	}
	m.editCommand(tea.KeyMsg{Type: tea.KeyDown})
	m.editCommand(tea.KeyMsg{Type: tea.KeyTab})
	if string(m.input) != "/logs" || m.menuOpen || m.screen != "" {
		t.Fatal("Tab should complete without executing")
	}
	m.input, m.cursor, m.menuOpen = []rune("/ru"), 3, true
	m.editCommand(tea.KeyMsg{Type: tea.KeyEsc})
	if string(m.input) != "/ru" || m.menuOpen {
		t.Fatal("Esc discarded text")
	}
	if cmd := m.executeCommand("/puff"); cmd != nil || !strings.Contains(m.View(), "Настройки") {
		t.Fatal("Puff must answer locally")
	}
	m.leaveScreen()
	for _, cols := range []int{80, 40, 24, 14} {
		for _, height := range []int{24, 10, 6, 3, 2} {
			m.width, m.height = cols, height
			lines := strings.Split(m.View(), "\n")
			prompt := strings.TrimSpace(ansi.Strip(lines[len(lines)-1]))
			if prompt == "" && len(lines) >= 2 {
				prompt = strings.TrimSpace(ansi.Strip(lines[len(lines)-2]))
			}
			if len(lines) > height || !strings.HasPrefix(prompt, ">") || !strings.Contains(m.View(), "connected") {
				t.Fatalf("%dx%d: input or status inaccessible: %q", cols, height, m.View())
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > cols {
					t.Fatalf("%dx%d: wide line %q", cols, height, line)
				}
			}
		}
	}
}

func TestPromptUsesSlimCaret(t *testing.T) {
	m := &teaModel{theme: dashboardTheme{colors: termenv.TrueColor}}
	if got := ansi.Strip(m.prompt(80)); got != "> Введите / для просмотра команд." {
		t.Fatalf("empty prompt: %q", got)
	}
	m.input, m.cursor = []rune("/logs"), 5
	want := "> gs▏"
	if runtime.GOOS == "windows" {
		want = "> gs|"
	}
	if got := ansi.Strip(m.prompt(5)); got != want {
		t.Fatalf("end of scrolled input: %q", got)
	}
	m.cursor = 2
	if got := m.prompt(80); !strings.Contains(got, "\x1b[4mo"+Reset) || ansi.Strip(got) != "> /logs" {
		t.Fatalf("caret inside command: %q", got)
	}
}

func TestDashboardFidelityLayout(t *testing.T) {
	m := &teaModel{width: 72, height: 20, state: "error", frame: -1,
		phrase: "Кажется, приплыли..", phrases: true,
		detail: "WARP: таймаут. Проверь подключение.",
		theme:  dashboardTheme{colors: termenv.TrueColor}}
	header := m.header()
	if header.statusY != 1 || ansi.Strip(header.rows[0]) != strings.Repeat(" ", 17) {
		t.Fatalf("title must begin a row below PUFF: %+v", header)
	}
	view := ansi.Strip(m.View())
	ordered := []string{"! failed", m.phrase, "│ Истекло время ожидания.", logAction, retryAction, "Введите /"}
	for i := 1; i < len(ordered); i++ {
		if strings.Index(view, ordered[i-1]) < 0 || strings.Index(view, ordered[i]) <= strings.Index(view, ordered[i-1]) {
			t.Fatalf("invalid order of %q and %q in %q", ordered[i-1], ordered[i], view)
		}
	}

	m.input, m.menuOpen = []rune{'/'}, true
	rows, y, _, visible := m.dashboard()
	if visible < 2 || !strings.Contains(ansi.Strip(rows[y-1]), "┌") || !strings.Contains(rows[y], "\x1b[48;2;") {
		t.Fatalf("menu lacks border or row highlight: %q", rows)
	}
	left := strings.Index(ansi.Strip(rows[y]), "Подключиться")
	right := strings.Index(ansi.Strip(rows[y+1]), "Журнал")
	if left < 0 || right < 0 || ansi.StringWidth(ansi.Strip(rows[y])[:left]) != ansi.StringWidth(ansi.Strip(rows[y+1])[:right]) {
		t.Fatal("command descriptions must begin in the same column")
	}
}

func TestJournalMirroredErrors(t *testing.T) {
	at := time.Now()
	background := core.ServiceEvent{Time: at, Message: "failed — Сеть недоступна", Level: "ERR"}
	app := core.ServiceEvent{Time: at.Add(time.Second), Message: "Сеть недоступна", Level: "ERR"}
	feed := &acceptanceFeed{events: []core.ServiceEvent{background, app, app}}
	m := &teaModel{width: 40, height: 20, feed: feed, screen: "logs",
		panel: bubblesviewport.New(38, 16)}
	m.refreshLogs()
	if count := strings.Count(ansi.Strip(m.View()), "недоступна"); count != 2 || len(feed.events) != 3 {
		t.Fatal("only the corresponding UI copy of a service error should be hidden")
	}
	if mirroredFailure(background, core.ServiceEvent{Time: at.Add(3 * time.Second), Message: app.Message, Level: "ERR"}) {
		t.Fatal("distinct attempts must be retained")
	}
}

func TestNoticeFailureMessages(t *testing.T) {
	for input, want := range map[string]string{
		"HTTPS по IPv4: таймаут на этапе TLS (3.0s)":         "Истекло время ожидания.",
		"сначала отключи другой VPN, затем повтори /connect": "Обнаружено другое VPN-подключение.",
		"": "Пафу нужна помощь.",
	} {
		if got := actionableFailure(input); !strings.HasPrefix(got, want) {
			t.Errorf("actionableFailure(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestHelpUsesRegistryAndRuntimeInfo(t *testing.T) {
	feed := &acceptanceFeed{state: "connected", theme: "light"}
	content := strings.Join(helpLines(feed), "\n")
	for _, want := range []string{"Openwe " + AppVersion, "Xray 26.11.9", "/puff"} {
		if !strings.Contains(content, want) {
			t.Errorf("help missing %q", want)
		}
	}
	for _, command := range visibleCommands(false) {
		if !strings.Contains(content, command.Name+" — "+command.Detail) {
			t.Errorf("help missing %s", command.Name)
		}
	}
	if strings.Contains(content, "/update") || strings.Contains(content, "/help") || strings.Contains(content, "/ui") || strings.Contains(content, "/autorun") {
		t.Fatal("obsolete command listed in /puff")
	}
	m := newTeaModel(context.Background(), nil, feed)
	m.Update(tea.WindowSizeMsg{Width: 24, Height: 12})
	m.executeCommand("/help")
	initial := m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.View() == initial || m.panel.YOffset == 0 {
		t.Fatal("help did not scroll in a narrow window")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.screen != "" {
		t.Fatal("escape did not close help")
	}
}

func TestPuffSettingsOrderAndCompactHelp(t *testing.T) {
	feed := &acceptanceFeed{state: "connected", theme: "light"}
	m := newTeaModel(context.Background(), nil, feed)
	m.Update(tea.WindowSizeMsg{Width: 72, Height: 36})
	m.executeCommand("/puff")
	view := ansi.Strip(m.View())
	last := -1
	for _, label := range []string{"Автозапуск", "Автоподключение", "Маршрутизация", "Анимация Пафа"} {
		index := strings.Index(view, label)
		if index <= last {
			t.Fatalf("settings out of order at %q: %s", label, view)
		}
		last = index
	}
	if strings.Contains(m.View(), "\x1b[48;") || strings.Contains(view, "Apple Silicon") || strings.Contains(view, "/exit закрывает интерфейс") {
		t.Fatalf("unexpected artwork or footer on /puff: %s", view)
	}
}

type movingFeed struct{ state, detail string }

func (s *movingFeed) ConnectionStatus() (string, string) { return s.state, s.detail }

func TestPuffAnimationFollowsObservedState(t *testing.T) {
	now := time.Now()
	feed := &movingFeed{state: "connected"}
	m := &teaModel{feed: feed, state: "connected", frame: -1, animation: true}
	m.refreshState(now)
	if m.frame != -1 || !m.reactionUntil.IsZero() {
		t.Fatal("adopted connection should stay still")
	}
	feed.state = "connecting"
	m.refreshState(now)
	if m.frame < 0 {
		t.Fatal("connecting should animate")
	}
	line := m.phrase
	m.refreshState(now.Add(200 * time.Millisecond))
	if line != m.phrase {
		t.Fatal("phrase changed without a state change")
	}
	feed.state = "connected"
	m.refreshState(now.Add(400 * time.Millisecond))
	if m.frame != -1 || m.reactionUntil.IsZero() {
		t.Fatal("expected one reaction")
	}
	m.refreshState(now.Add(600 * time.Millisecond))
	if !m.reactionUntil.IsZero() {
		t.Fatal("reaction must finish")
	}
	m.animation = false
	feed.state, feed.detail = "error", "Тестовая ошибка"
	m.refreshState(now.Add(800 * time.Millisecond))
	if m.frame != -1 || !m.reactionUntil.IsZero() || m.detail != feed.detail {
		t.Fatal("static mode must show actual error state")
	}
}

func TestInputRuleIsFixedAcrossCommandMenuNavigation(t *testing.T) {
	for _, size := range [][2]int{{84, 23}, {28, 8}} {
		m := &teaModel{width: size[0], height: size[1], state: "disconnected", frame: -1,
			theme: dashboardTheme{colors: termenv.TrueColor}}
		plain, _, _, _ := m.dashboard()
		input := slices.IndexFunc(plain, func(row string) bool {
			return strings.HasPrefix(strings.TrimSpace(ansi.Strip(row)), "> ")
		})
		if input < 1 || plain[input-1] != m.inset(m.rule()) {
			t.Fatal("closed menu has no input divider")
		}
		m.input, m.cursor, m.menuOpen = []rune{'/'}, 1, true
		for i := 0; i < len(m.commands()); i++ {
			rows, _, _, visible := m.dashboard()
			if visible == 0 || len(rows) != m.height || rows[input-1] != plain[input-1] ||
				!strings.HasPrefix(strings.TrimSpace(ansi.Strip(rows[input])), "> /") ||
				strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "└") {
				t.Fatalf("menu moved the divider at %vx%v: %q", m.width, m.height, rows)
			}
			m.editCommand(tea.KeyMsg{Type: tea.KeyDown})
		}
	}
}

func TestEmptyCommandPromptRequiresSlash(t *testing.T) {
	m := newTeaModel(t.Context(), nil, &acceptanceFeed{state: "disconnected"})
	for _, msg := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'?'}},
		{Type: tea.KeyRunes, Runes: []rune{'ж'}},
		{Type: tea.KeySpace},
		{Type: tea.KeyRunes, Runes: []rune("connect"), Paste: true},
	} {
		m.editCommand(msg)
		if len(m.input) != 0 || m.menuOpen {
			t.Fatalf("input started without slash: %q", m.input)
		}
	}
	m.editCommand(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m.editCommand(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("connect")})
	if got := string(m.input); got != "/connect" {
		t.Fatalf("slash did not enable command input: %q", got)
	}

	m.input, m.cursor = nil, 0
	m.editCommand(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/logs"), Paste: true})
	if got := string(m.input); got != "/logs" {
		t.Fatalf("pasted command was not accepted: %q", got)
	}

	m.input, m.cursor, m.menuOpen = nil, 0, false
	m.history, m.historyIndex = []string{"/help"}, 1
	m.editCommand(tea.KeyMsg{Type: tea.KeyUp})
	if got := string(m.input); got != "/help" {
		t.Fatalf("history navigation failed: %q", got)
	}
}

func TestDoubleEscapeQuitsOnlyFromEmptyDashboard(t *testing.T) {
	m := newTeaModel(t.Context(), nil, &acceptanceFeed{state: "connected"})
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	press := func(key tea.KeyMsg) tea.Cmd {
		_, cmd := m.Update(key)
		return cmd
	}
	m.executeCommand("/puff")
	if cmd := press(esc); cmd != nil || m.screen != "" {
		t.Fatal("Escape must close the settings screen")
	}
	if cmd := press(esc); cmd != nil {
		t.Fatal("the Escape that closed a screen counted toward quitting")
	}
	press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if cmd := press(esc); cmd != nil {
		t.Fatal("an intervening key did not disarm Escape")
	}
	m.lastExitEscape = time.Now().Add(-time.Second)
	if cmd := press(esc); cmd != nil {
		t.Fatal("an expired Escape unexpectedly quit")
	}
	cmd := press(esc)
	if cmd == nil {
		t.Fatal("the second Escape did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("double Escape must quit the TUI")
	}

	press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if cmd := press(esc); cmd != nil || m.menuOpen || string(m.input) != "/" {
		t.Fatal("Escape must close the command menu and preserve the input")
	}
	if cmd := press(esc); cmd != nil {
		t.Fatal("Escape quit with a command still in the prompt")
	}
}

func TestRulesIgnoreCharacterlessConsoleInput(t *testing.T) {
	m := newTeaModel(t.Context(), nil, &testDashboardFeed{draft: "# комментарий"})
	m.executeCommand("/rules")
	before := string(m.draft)
	m.selecting, m.draftAnchor, m.draftCursor = true, 2, 6
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}})
	if string(m.draft) != before || !m.selecting || m.draftAnchor != 2 || m.draftCursor != 6 {
		t.Fatal("characterless key changed the rule draft or selection")
	}

	m.selecting, m.draftCursor = false, len(m.draft)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{0}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\r\n# вставка"), Paste: true})
	if got := string(m.draft); got != before+"?\n# вставка" {
		t.Fatalf("printable input or paste lost: %q", got)
	}
}

func TestRuleNumbersAlignAtLeftEdge(t *testing.T) {
	m := newTeaModel(t.Context(), nil, &testDashboardFeed{draft: strings.Repeat("example.org\n", 12)})
	m.Update(tea.WindowSizeMsg{Width: 45, Height: 22})
	m.executeCommand("/rules")
	m.ruleErrorLine = 10
	m.refreshDraft()
	lines := strings.Split(ansi.Strip(m.panel.View()), "\n")
	for _, tc := range []struct {
		row    int
		prefix string
	}{{0, "1    "}, {8, "9    "}, {9, "10 ! "}, {10, "11   "}} {
		if got := lines[tc.row]; !strings.HasPrefix(got, tc.prefix+"example.org") {
			t.Errorf("line %d: %q", tc.row+1, got)
		}
	}
	if len(m.rulesHeading()) != 2 {
		t.Fatal("extra rows in rules heading")
	}
}
