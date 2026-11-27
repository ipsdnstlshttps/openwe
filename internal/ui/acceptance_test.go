package ui

import (
	"context"
	"errors"
	"fmt"
	"openwe/internal/core/socks5"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"openwe/internal/app"
	"openwe/internal/core"
	"openwe/internal/profile"
	"openwe/internal/release"

	bubblesviewport "github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type acceptanceFeed struct {
	state, detail, draft string
	theme                string
	events               []core.ServiceEvent
	commands             []string
}

func (f *acceptanceFeed) PuffSettings() app.PuffSettings {
	return app.PuffSettings{
		Autoconnect: app.ToggleState{Available: true, Enabled: true},
		Startup:     app.ToggleState{Available: true, Enabled: true},
		Motion:      app.ToggleState{Available: true, Enabled: true},
	}
}
func (*acceptanceFeed) SetPuffSetting(context.Context, string, bool) error { return nil }

func (f *acceptanceFeed) UIOptions() (string, bool, bool) {
	return f.theme, true, true
}

func (f *acceptanceFeed) ConnectionStatus() (string, string) { return f.state, f.detail }
func (f *acceptanceFeed) LogEvents() []core.ServiceEvent     { return f.events }
func (f *acceptanceFeed) ConnectionMode() string             { return "tun" }
func (f *acceptanceFeed) CoreLabel() string                  { return "Xray 26.11.9" }
func (f *acceptanceFeed) UsesFullWARP() bool                 { return true }
func (f *acceptanceFeed) LoadRulesDraft() (string, error)    { return f.draft, nil }
func (f *acceptanceFeed) SaveRulesDraft(text string) error {
	if _, _, err := (profile.Routes{Text: text}).Parse(); err != nil {
		return err
	}
	f.draft = text
	return nil
}
func (f *acceptanceFeed) change(state, detail string) {
	f.state, f.detail = state, detail
	if state == "error" {
		f.events = append(f.events, core.ServiceEvent{Time: time.Now(), Message: detail, Level: "ERR"})
	}
}

func TestTerminalAcceptance(t *testing.T) {
	now := time.Now()
	feed := &acceptanceFeed{state: "preparing", draft: "domain:example.org"}
	handler := func(_ context.Context, command string) (string, bool) {
		feed.commands = append(feed.commands, command)
		if command == "/disconnect" && feed.detail == "стоп недоступен" {
			return feed.detail, false
		}
		return "", command == "/exit"
	}
	newModel := func() *teaModel {
		return &teaModel{ctx: context.Background(), width: 80, height: 24,
			feed: feed, handle: handler, state: feed.state, detail: feed.detail, animation: true, phrases: true,
			frame: -1, panel: bubblesviewport.New(78, 20),
			theme: dashboardTheme{colors: termenv.TrueColor}}
	}
	m := newModel()
	snapshot := func(state, detail string) {
		feed.change(state, detail)
		now = now.Add(200 * time.Millisecond)
		m.Update(tickMsg(now))
	}
	key := func(k tea.KeyType) tea.Cmd {
		_, command := m.Update(tea.KeyMsg{Type: k})
		return command
	}
	send := func(command string) tea.Cmd {
		m.input, m.cursor = nil, 0
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)})
		return key(tea.KeyEnter)
	}
	run := func(cmd tea.Cmd) {
		t.Helper()
		if cmd == nil {
			t.Fatal("missing command")
		}
		m.Update(cmd())
	}
	view := func(want string) {
		t.Helper()
		if !strings.Contains(ansi.Strip(m.View()), want) {
			t.Fatalf("missing %q in %q", want, ansi.Strip(m.View()))
		}
	}
	view("processing")
	snapshot("error", "Профиль: недоступен сервер регистрации")
	view("Не удалось подготовить профиль WARP.")
	m.Update(tea.WindowSizeMsg{Width: 24, Height: 15})
	view("профиль WARP.")
	view(retryAction)
	view(logAction)
	rows, _, _, _ := m.dashboard()
	clicked := false
	for y, row := range rows {
		if recoveryClick(row, 3) == "/connect" {
			_, cmd := m.Update(tea.MouseMsg{X: 3, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			run(cmd)
			clicked = true
			break
		}
	}
	if !clicked || feed.commands[len(feed.commands)-1] != "/connect" {
		t.Fatal("failed view could not retry with the mouse after resize")
	}
	snapshot("preparing", "")
	snapshot("connecting", "")
	view("connecting")
	snapshot("error", "Соединение: таймаут")
	view("Истекло время")
	run(send("/connect"))
	snapshot("connecting", "")
	snapshot("connected", "")
	if m.reactionUntil.IsZero() {
		t.Fatal("no success reaction")
	}
	snapshot("connected", "")
	if !m.reactionUntil.IsZero() || m.frame >= 0 {
		t.Fatal("connected must settle")
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	send("/logs")
	if m.lastLogError < 0 {
		t.Fatal("last error was not indexed")
	}
	key(tea.KeyHome)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	view("ERR")
	key(tea.KeyEsc)
	send("/rules")
	view("F5 Сохранить")
	m.draft = []rune("domain:example.org\n!")
	m.draftCursor = 0
	key(tea.KeyF5)
	view("строка 2")
	view("2  !")
	if m.draftCursor != len("domain:example.org\n") {
		t.Fatal("cursor did not jump to invalid rule")
	}
	m.draft = []rune("domain:example.com")
	m.draftCursor = len(m.draft)
	if key(tea.KeyF5) != nil || m.saved != "domain:example.com" || feed.draft != m.saved {
		t.Fatal("Full WARP save must not reconnect")
	}
	key(tea.KeyEsc)
	run(send("/disconnect"))
	snapshot("disconnecting", "")
	view("disconnecting")
	snapshot("disconnected", "")
	view("disconnected")
	snapshot("connected", "стоп недоступен")
	run(send("/disconnect"))
	view("стоп недоступен")
	view("connected")
	m = newModel()
	if m.frame != -1 || !m.reactionUntil.IsZero() {
		t.Fatal("adopted connection animated")
	}
	m.animation, m.phrases, m.theme.light = false, false, true
	snapshot("error", "ошибка")
	view("failed")
	if m.frame != -1 || !m.reactionUntil.IsZero() {
		t.Fatal("disabled animation ran")
	}
	send("/puff")
	view("Настройки")
	key(tea.KeyEsc)
	exit := send("/exit")
	if exit == nil {
		t.Fatal("missing exit")
	}
	if msg, ok := exit().(commandMsg); !ok || !msg.exit {
		t.Fatal("exit failed")
	}
}

func TestDisconnectFadeSettles(t *testing.T) {
	if fadeColor("#ffffff", "#000000", 0) != "#ffffff" ||
		fadeColor("#ffffff", "#000000", 9) != "#000000" {
		t.Fatal("wrong fade endpoints")
	}
	feed := &acceptanceFeed{state: "disconnecting"}
	m := &teaModel{feed: feed, state: "connected", frame: -1, animation: true}
	for range 20 {
		m.refreshState(time.Now())
	}
	if m.frame != 9 {
		t.Fatal("disconnecting fade loops")
	}
	var line interface{ LineNumber() int }
	_, _, err := (profile.Routes{Text: "# comment\n!"}).Parse()
	if !errors.As(err, &line) || line.LineNumber() != 2 {
		t.Fatal("validator lost line metadata")
	}
}

// TestVisualFixture runs only when a QA script opens an isolated Terminal window.
func TestVisualFixture(t *testing.T) {
	state := os.Getenv("OPENWE_QA_TUI_STATE")
	if state == "" {
		t.Skip("native visual fixture")
	}
	switch state {
	case "preparing", "connecting", "connected", "disconnecting", "disconnected", "error", "waiting-vpn":
	default:
		t.Fatal("unknown fixture state")
	}
	at := time.Date(2026, 11, 24, 10, 42, 1, 0, time.Local)
	feed := &acceptanceFeed{
		state: state, theme: os.Getenv("OPENWE_QA_THEME"),
		draft:  "# Видео\ndomain:example.org\n\n# IP-диапазоны\n192.0.2.0/24\n",
		detail: "Обнаружено другое VPN-подключение.",
		events: []core.ServiceEvent{
			{Time: at, Level: "INFO", Message: "Подготовка локального профиля"},
			{Time: at.Add(time.Second), Level: "OK", Message: "Профиль WARP готов"},
			{Time: at.Add(2 * time.Second), Level: "INFO", Message: "Запуск системного туннеля"},
			{Time: at.Add(5 * time.Second), Level: "ERR", Message: "failed — HTTPS по IPv4: превышено время ожидания"},
			{Time: at.Add(5 * time.Second), Level: "ERR", Message: "HTTPS по IPv4: превышено время ожидания"},
			{Time: at.Add(12 * time.Second), Level: "OK", Message: "Подключение установлено, системные маршруты и HTTPS проверены"},
		},
	}
	for i := 0; i < 10; i++ {
		feed.events = append(feed.events,
			core.ServiceEvent{Time: at.Add(time.Duration(20+i*2) * time.Second), Level: "INFO", Message: "Подготовка демонстрационного профиля WARP"},
			core.ServiceEvent{Time: at.Add(time.Duration(21+i*2) * time.Second), Level: "OK", Message: "Демонстрационный туннель подключён"})
		feed.draft += fmt.Sprintf("domain:sample-%02d.example.org\n192.0.2.0/24\n", i)
	}
	duration := 2200 * time.Millisecond
	wheel := os.Getenv("OPENWE_QA_WHEEL")
	logSelection := os.Getenv("OPENWE_QA_LOG_SELECTION")
	if wheel != "" || logSelection != "" {
		duration = 4400 * time.Millisecond
	}
	ctx, stop := context.WithTimeout(context.Background(), duration)
	defer stop()
	source, adapter := newVisualProfiles(t, feed)
	m := newTeaModel(ctx, func(_ context.Context, command string) (string, bool) {
		return "", command == "/exit"
	}, source)
	switch os.Getenv("OPENWE_QA_TUI_SCREEN") {
	case "", "main":
	case "menu", "menu-next":
		m.executeCommand("/")
		if os.Getenv("OPENWE_QA_TUI_SCREEN") == "menu-next" {
			m.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
	case "logs", "logs-selection":
		m.executeCommand("/logs")
		if os.Getenv("OPENWE_QA_TUI_SCREEN") == "logs-selection" {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
		}
	case "rules":
		m.executeCommand("/rules")
	case "rule-error":
		m.executeCommand("/rules")
		m.draft = []rune("domain:telegram.org\n# test\n192.0.2.0/24\ndomain:\n")
		m.editRules(tea.KeyMsg{Type: tea.KeyCtrlS})
	case "puff":
		m.executeCommand("/puff")
	case "profiles", "profile-import", "profile-multi", "profile-error", "profile-preflight", "profile-connecting", "profile-connected", "profile-rollback", "profile-failed":
		m.executeCommand("/profiles")
		key := func(msg tea.KeyMsg) {
			if _, cmd := m.Update(msg); cmd != nil {
				m.Update(cmd())
			}
		}
		switch os.Getenv("OPENWE_QA_TUI_SCREEN") {
		case "profile-preflight", "profile-connecting", "profile-connected", "profile-rollback", "profile-failed":
			rows := source.ProfileRows()
			key(tea.KeyMsg{Type: tea.KeyDown})
			_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if cmd == nil || m.switchingProfile != rows[2].ID {
				t.Fatal("expected live profile selection")
			}
			switch os.Getenv("OPENWE_QA_TUI_SCREEN") {
			case "profile-connecting":
				adapter.state = core.Snapshot{State: "starting"}
				m.refreshProfiles(true)
			case "profile-connected":
				adapter.state = core.Snapshot{State: "connected", ProfileID: rows[2].ID}
				m.Update(cmd())
			case "profile-rollback":
				m.Update(profileResult{next: "list", focus: 2, err: errors.New("не удалось подключить профиль «Прага».\nПредыдущее подключение восстановлено.")})
			case "profile-failed":
				adapter.state = core.Snapshot{State: "error"}
				m.Update(profileResult{next: "list", focus: 2, err: errors.New("не удалось подключить профиль «Прага».\nНе удалось восстановить предыдущее подключение.")})
			}

		case "profile-import", "profile-error":
			key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
			if os.Getenv("OPENWE_QA_TUI_SCREEN") == "profile-error" {
				key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("vless://invalid"), Paste: true})
				key(tea.KeyMsg{Type: tea.KeyEnter})
			}
		case "profile-multi":
			key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
			key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(visualProfilesJSON), Paste: true})
			key(tea.KeyMsg{Type: tea.KeyEnter})

		}
	case "update-manual":
		m.update.client = release.Client{}
		m.executeCommand("/update")
	case "update-background-error":
		m.Update(updateResult{err: errors.New("не удалось связаться с GitHub Releases")})
	case "update-notice":
		m.update.found = &release.Update{Version: "0.1.28"}
	case "update", "update-confirm":
		m.update.found = &release.Update{Version: "0.1.28", Size: 15500000, NotesURL: "https://example.org/openwe/release"}
		m.executeCommand("/update")
		if os.Getenv("OPENWE_QA_TUI_SCREEN") == "update-confirm" {
			m.updateKey("enter")
		}
	default:
		t.Fatal("unknown fixture screen")
	}
	draft, caret, selection := string(m.draft), m.draftCursor, m.puffSelected
	if wheel != "" || logSelection != "" {
		m.panel.GotoTop()
	}
	if err := runTeaModel(m); err != nil {
		t.Fatal(err)
	}
	if wheel != "" {
		if string(m.draft) != draft || m.draftCursor != caret || m.puffSelected != selection || m.panel.YOffset <= 0 {
			t.Fatalf("native %s: offset %d or content/selection changed", wheel, m.panel.YOffset)
		}
		if err := os.WriteFile(wheel, []byte(fmt.Sprintf("offset=%d caret=%d selection=%d\n", m.panel.YOffset, m.draftCursor, m.puffSelected)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if logSelection != "" {
		text := m.journal.text()
		if !strings.Contains(text, "HTTPS по IPv4") {
			t.Fatalf("native mouse drag did not select the expected error: %q", text)
		}
		if err := os.WriteFile(logSelection, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type visualProfiles struct {
	*acceptanceFeed
	profileSource
}

func (f visualProfiles) UpdateAllowed() bool { return f.state == "disconnected" || f.state == "error" }
func (f visualProfiles) InstallUpdate(context.Context, release.Client, release.Update) error {
	return errors.New("visual fixture")
}

const visualProfilesJSON = `{"outbounds":[
	{"protocol":"vless","tag":"Стокгольм","settings":{"address":"stockholm.example","port":443,"id":"00000000-0000-4000-8000-000000000001","encryption":"none"},"streamSettings":{"security":"tls"}},
	{"protocol":"vless","tag":"Прага","settings":{"address":"prague.example","port":443,"id":"00000000-0000-4000-8000-000000000001","encryption":"none"},"streamSettings":{"security":"tls"}},
	{"protocol":"shadowsocks"}
]}`

func newVisualProfiles(t *testing.T, feed *acceptanceFeed) (visualProfiles, *visualProfileAdapter) {
	t.Helper()
	adapter := &visualProfileAdapter{state: core.Snapshot{State: "disconnected"}}
	ctl := app.New(adapter, nil)
	if err := ctl.InitProfiles(filepath.Join(t.TempDir(), "profiles.json"), true); err != nil {
		t.Fatal(err)
	}
	nodes, err := profile.ImportVLESS(visualProfilesJSON)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.EditProfiles([]profile.Entry{nodes[0].Entry, nodes[1].Entry}); err != nil {
		t.Fatal(err)
	}
	if feed.state == "connected" || feed.state == "waiting-vpn" {
		rows := ctl.ProfileRows()
		if _, err := ctl.SelectProfile(t.Context(), rows[1].ID); err != nil {
			t.Fatal(err)
		}
		adapter.state = core.Snapshot{State: feed.state, ProfileID: rows[1].ID, Latency: 240 * time.Millisecond}
	}
	return visualProfiles{feed, ctl}, adapter
}

type visualProfileAdapter struct {
	socks5.Proxy
	state core.Snapshot
}

func (a *visualProfileAdapter) Snapshot() core.Snapshot { return a.state }

func TestSharedFooterAcrossScreens(t *testing.T) {
	feed := &acceptanceFeed{state: "connected"}
	source, _ := newVisualProfiles(t, feed)
	m := newTeaModel(t.Context(), func(context.Context, string) (string, bool) { return "", false }, source)
	for _, size := range []tea.WindowSizeMsg{{Width: 84, Height: 23}, {Width: 40, Height: 23}, {Width: 29, Height: 8}} {
		for _, command := range []string{"/", "/logs", "/rules", "/profiles", "/puff", "/update"} {
			m.screen = ""
			m.Update(size)
			m.executeCommand(command)
			check := func() {
				t.Helper()
				lines := strings.Split(m.View(), "\n")
				separator := size.Height - len(m.footer("", ""))
				if len(lines) != size.Height || lines[separator] != m.inset(m.rule()) ||
					strings.TrimSpace(ansi.Strip(lines[separator+1])) == "" {
					t.Fatalf("%s at %dx%d: misplaced footer: %q", command, size.Width, size.Height, lines)
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size.Width {
						t.Fatalf("%s at %dx%d: wide line %q", command, size.Width, size.Height, line)
					}
				}
			}
			check()
			if command == "/profiles" {
				for _, page := range []string{"import", "review", "rename"} {
					m.profiles.page, m.profiles.problem, m.profiles.focus = page, "Некорректная ссылка VLESS", 0
					if page == "review" {
						m.profiles.nodes = []profile.ImportedNode{{Problem: "Неподдерживаемый протокол"}}
						m.profiles.checked = []bool{false}
					}
					m.refreshProfiles(true)
					check()
				}
			}
		}
	}
}

func TestProfileSwitchIndicatorFollowsController(t *testing.T) {
	feed := &acceptanceFeed{state: "connected"}
	source, adapter := newVisualProfiles(t, feed)
	m := newTeaModel(t.Context(), nil, source.profileSource.(*app.Controller))
	m.theme.colors = termenv.TrueColor
	m.openProfiles("")
	m.profileKey(tea.KeyMsg{Type: tea.KeyDown})
	operation := m.profileKey(tea.KeyMsg{Type: tea.KeyEnter})
	active := m.theme.status("connected", "●  ")
	pending := m.theme.selected("·  ", connectingDark, connectingLight)
	if operation == nil || !strings.Contains(m.View(), active) || !strings.Contains(m.View(), pending) ||
		!strings.Contains(m.View(), "Задержка") || strings.Count(m.View(), "240 мс") != 1 {
		t.Fatal("preflight did not show both the active and pending connections")
	}
	adapter.state = core.Snapshot{State: "starting"}
	m.Update(tickMsg(time.Now()))
	if strings.Contains(m.View(), active) || !strings.Contains(m.View(), pending) || strings.Contains(m.View(), "240 мс") {
		t.Fatal("the old green marker survived teardown")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.screen != "" || m.state != "connecting" {
		t.Fatalf("escape did not show actual controller state: %q, %q", m.screen, m.state)
	}
	adapter.state = core.Snapshot{State: "error"}
	m.Update(profileResult{err: errors.New("Не удалось восстановить предыдущее подключение.")})
	if m.switchingProfile != "" || m.state != "error" || !strings.Contains(m.View(), "Не удалось восстановить") {
		t.Fatal("the error did not reach the dashboard after leaving profiles")
	}
}

func TestUpdateCheckFailureBackgroundAndManual(t *testing.T) {
	c := app.New(&socks5.Proxy{}, nil)
	m := newTeaModel(t.Context(), c.Handle, c)
	m.update.found = &release.Update{Version: "0.2.0"}
	result := updateResult{err: errors.New("Не удалось связаться с GitHub Releases")}
	m.Update(result)
	if m.update.found == nil || strings.Contains(m.dashboardNotice().message, "GitHub") {
		t.Fatal("background failure replaced a known update with an error")
	}
	events := c.LogEvents()
	if !slices.ContainsFunc(events, func(event core.ServiceEvent) bool {
		return event.Level == "WARN" && strings.Contains(event.Message, "Фоновая проверка обновлений")
	}) {
		t.Fatal("background failure was missing from the log")
	}
	m.update.manual, m.update.visible = true, true
	m.Update(result)
	message := m.dashboardNotice().message
	if !strings.Contains(message, "Текущая версия: "+AppVersion) || !strings.Contains(message, "GitHub Releases") {
		t.Fatalf("manual failure was not shown: %q", message)
	}
}

func TestProfileFooterRemainsFixedWhenLongListScrolls(t *testing.T) {
	feed := &acceptanceFeed{state: "connected"}
	source, _ := newVisualProfiles(t, feed)
	template := strings.Split(visualProfilesJSON, "\n")[1]
	var outbounds []string
	for i := 0; i < 40; i++ {
		node := strings.NewReplacer("Стокгольм", strings.Repeat("Длинное имя ", 7), "stockholm.example", fmt.Sprintf("node-%d.example", i)).Replace(template)
		outbounds = append(outbounds, strings.TrimSuffix(strings.TrimSpace(node), ","))
	}
	nodes, err := profile.ImportVLESS(`{"outbounds":[` + strings.Join(outbounds, ",") + "]}")
	if err != nil {
		t.Fatal(err)
	}
	var entries []profile.Entry
	for _, node := range nodes {
		entries = append(entries, node.Entry)
	}
	if n, err := source.EditProfiles(entries); err != nil || n != 40 {
		t.Fatalf("added %d profiles: %v", n, err)
	}
	m := newTeaModel(t.Context(), nil, source)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 23})
	m.openProfiles("")
	before := strings.Split(m.View(), "\n")
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	after := strings.Split(m.View(), "\n")
	if m.panel.YOffset == 0 || !slices.Equal(before[20:], after[20:]) {
		t.Fatal("profile scrolling moved the footer")
	}
	for _, row := range after {
		if ansi.StringWidth(row) > 40 {
			t.Fatal("long profile name overflowed the window")
		}
	}
}
