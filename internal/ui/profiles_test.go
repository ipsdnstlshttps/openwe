package ui

import (
	"context"
	"openwe/internal/core/socks5"
	"path/filepath"
	"strings"
	"testing"

	"openwe/internal/app"
	"openwe/internal/release"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestProfilesKeyboardWithRealImporterAndStore(t *testing.T) {
	c := app.New(&socks5.Proxy{}, nil)
	if err := c.InitProfiles(filepath.Join(t.TempDir(), "profiles.json"), true); err != nil {
		t.Fatal(err)
	}
	m := newTeaModel(t.Context(), c.Handle, c)
	key := func(value tea.KeyType) {
		t.Helper()
		if _, cmd := m.Update(tea.KeyMsg{Type: value}); cmd != nil {
			m.Update(cmd())
		}
	}
	write := func(value string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value), Paste: true})
	}
	command := func(value string) { write(value); key(tea.KeyEnter) }
	view := func() string { return ansi.Strip(m.View()) }
	command("/profiles")
	if m.screen != "profiles" || !strings.Contains(view(), "WARP") {
		t.Fatal(view())
	}
	key(tea.KeyDown)
	key(tea.KeyEnter)
	if m.profiles.page != "import" {
		t.Fatal(view())
	}
	write("vless://00000000-0000-4000-8000-000000000001@first.example:443?type=tcp&security=tls#First")
	if !strings.Contains(view(), "first.example") || !strings.Contains(view(), "Вставьте ссылку VLESS или JSON.") {
		t.Fatal("profile input did not display the pasted text")
	}
	key(tea.KeyEnter)
	if got := c.ProfileRows(); m.profiles.page != "list" || len(got) != 2 || got[1].Name != "First" || !got[0].Selected {
		t.Fatal("single profile did not save directly")
	}
	if strings.Contains(view(), "first.example") {
		t.Fatal("profile credentials remained visible in the list")
	}
	key(tea.KeyDelete)
	if len(c.ProfileRows()) != 1 || m.profiles.page != "list" {
		t.Fatal("delete did not remove the unselected profile directly")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	write("vless://00000000-0000-4000-8000-000000000001@first.example:443?type=tcp&security=tls#First")
	key(tea.KeyEnter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	key(tea.KeyCtrlU)
	write("Renamed")
	key(tea.KeyEnter)
	if c.ProfileRows()[1].Name != "Renamed" {
		t.Fatal("rename failed")
	}
	key(tea.KeyEnter)
	if !c.ProfileRows()[1].Selected {
		t.Fatal("selection failed")
	}
	key(tea.KeyDelete)
	if m.profiles.page != "list" || len(c.ProfileRows()) != 2 {
		t.Fatal("allowed deletion of selected profile")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	outbound := `{"protocol":"vless","tag":"TAG","settings":{"vnext":[{"address":"ADDR","port":443,"users":[{"id":"00000000-0000-4000-8000-000000000001","encryption":"none"}]}]},"streamSettings":{"security":"tls"}}`
	out := func(tag, addr string) string { return strings.NewReplacer("TAG", tag, "ADDR", addr).Replace(outbound) }
	write("{\"outbounds\":[\n" + out("Second", "second.example") + ",\n" + out("Third", "third.example") + ",\n{\"protocol\":\"shadowsocks\"}\n]}")
	key(tea.KeyEnter)
	if m.profiles.page != "review" || !m.profiles.checked[0] || !m.profiles.checked[1] || m.profiles.checked[2] {
		t.Fatal("incorrect multi-import selection")
	}
	key(tea.KeySpace)
	key(tea.KeyEnter)
	if got := c.ProfileRows(); len(got) != 3 || got[2].Name != "Third" {
		t.Fatal("keyboard deselection ignored")
	}

	m.Update(tea.WindowSizeMsg{Width: 23, Height: 7})
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > 23 {
			t.Fatal("profile screen exceeds cell width")
		}
	}
	key(tea.KeyEsc)
	command("/puff")
	for i := 0; i < len(m.puffOptions) && m.puffOptions[m.puffSelected].key != "profiles"; i++ {
		key(tea.KeyDown)
	}
	key(tea.KeyEnter)
	key(tea.KeyEsc)
	if m.screen != "puff" {
		t.Fatal("escape did not return to settings")
	}
	key(tea.KeyEsc)
	command("/update")
	if m.screen != "" || !strings.Contains(view(), "Неизвестная команда.") || m.update.visible {
		t.Fatal(view())
	}
	key(tea.KeyEsc)
	if m.update.visible {
		t.Fatal("escape did not dismiss the update notice")
	}
}

type updateUIFixture struct {
	testDashboardFeed
	allowed bool
	calls   int
}

func (d *updateUIFixture) UpdateAllowed() bool { return d.allowed }
func (d *updateUIFixture) InstallUpdate(context.Context, release.Client, release.Update) error {
	d.calls++
	return nil
}

func TestUpdateKeyboardConfirmationDefaultsToCancel(t *testing.T) {
	source := &updateUIFixture{}
	m := newTeaModel(t.Context(), nil, source)
	m.update.found = &release.Update{Version: "0.2.0", Size: 1024}
	m.openUpdate()
	key := func(code tea.KeyType) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: code})
		return cmd
	}
	if cmd := key(tea.KeyEnter); cmd != nil || m.update.confirmation {
		t.Fatal("allowed active update")
	}
	source.allowed = true
	key(tea.KeyEnter)
	if m.screen != "" || !m.update.confirmation || m.update.confirm {
		t.Fatal("inline confirmation must default to cancel")
	}
	key(tea.KeyEnter)
	if m.update.confirmation || source.calls != 0 {
		t.Fatal("Enter did not cancel")
	}
	key(tea.KeyEnter)
	key(tea.KeyUp)
	cmd := key(tea.KeyEnter)
	if cmd == nil || source.calls != 0 {
		t.Fatal("installation must run off the UI loop")
	}
	m.Update(cmd())
	if source.calls != 1 || !m.update.installed {
		t.Fatal("did not finish the confirmed installation")
	}
}

func TestProfileMarkersMatchTheBanner(t *testing.T) {
	for _, width := range []int{25, 80} {
		for _, light := range []bool{false, true} {
			m := &teaModel{width: width, theme: dashboardTheme{colors: termenv.TrueColor, light: light}}
			for _, focused := range []bool{true, false} {
				for _, state := range []string{"disconnected", "connecting", "connected", "error", "waiting-vpn"} {
					row := m.profileColumns(state, "Imago", "VLESS", "", focused)
					mark := padLabel(stateMarker(statusText(state), m.theme.colors), 3)
					expected := m.theme.status(state, mark)
					if focused {
						dark, light := statusColors(state)
						expected = m.theme.selected(mark, dark, light)
					}
					if !strings.HasPrefix(row, expected) {
						t.Fatalf("marker for %s disagrees with banner at %d columns: %q", state, width, row)
					}
				}
			}
		}
	}
}

func TestProfileImportRendersMultilineTextWithoutTerminalControls(t *testing.T) {
	input := []rune("vless://profile.example\n\x1b]0;unexpected title\x07  {\"outbounds\": []}")
	rows, caret := profileImportRows(input, len(input), 24, 5)
	lines := strings.Join(rows, "\n")
	if !strings.Contains(lines, "vless://profile.example") || !strings.Contains(lines, "\"outbounds\"") ||
		strings.ContainsAny(lines, "\x1b\x07") || !strings.Contains(rows[caret], "│") {
		t.Fatalf("unexpected import field: %q", lines)
	}
}

func TestUpdateNoticeUsesPurpleLineInTheErrorArea(t *testing.T) {
	m := &teaModel{theme: dashboardTheme{colors: termenv.TrueColor}, update: updatePanel{
		found: &release.Update{Version: "0.2.0"},
	}}
	rows := m.dashboardNotice().rows(44, m.theme, false)
	if len(rows) != 2 || !strings.HasPrefix(rows[0], m.theme.accent("│")+" ") ||
		ansi.Strip(rows[0]) != "│ Доступно обновление: 0.2.0" || rows[1] != m.theme.accent("│")+" "+m.theme.accent("/update — обновиться") {
		t.Fatalf("unexpected update notice: %q", rows)
	}
	m.state = "failed"
	if rows := m.dashboardNotice().rows(44, m.theme, false); !strings.HasPrefix(rows[0], m.theme.status("failed", "│")+" ") {
		t.Fatalf("update overrode connection error: %q", rows)
	}
}

func TestWaitingNoticeUsesPurpleLineWithoutDisconnectHint(t *testing.T) {
	theme := dashboardTheme{colors: termenv.TrueColor}
	m := &teaModel{state: "waiting-vpn", theme: theme}
	rows := m.dashboardNotice().rows(84, theme, false)
	if len(rows) != 2 || !strings.HasPrefix(rows[0], theme.accent("│")+" ") || strings.Contains(strings.Join(rows, "\n"), "/disconnect") {
		t.Fatalf("unexpected waiting notice: %q", rows)
	}
	layout := layoutDashboard(84, 23, theme, m.state, "", 0, false)
	if status := ansi.Strip(strings.Join(layout.rows, "\n")); !strings.Contains(status, "Ⅱ waiting") || strings.Contains(status, "waiting-vpn") {
		t.Fatalf("unexpected waiting status: %q", status)
	}
}

func TestProfileErrorStaysAboveFooterSeparator(t *testing.T) {
	c := app.New(&socks5.Proxy{}, nil)
	if err := c.InitProfiles(filepath.Join(t.TempDir(), "profiles.json"), true); err != nil {
		t.Fatal(err)
	}
	m := newTeaModel(t.Context(), c.Handle, c)
	m.theme.colors = termenv.TrueColor
	m.executeCommand("/profiles")
	m.profileKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m.profileKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("vless://invalid"), Paste: true})
	cmd := m.profileKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	for _, size := range []tea.WindowSizeMsg{{Width: 84, Height: 23}, {Width: 29, Height: 7}} {
		m.Update(size)
		lines := strings.Split(m.View(), "\n")
		heading, footer := m.profileChrome()
		first := len(lines) - len(footer)
		if len(heading) != 2 || first <= len(heading) ||
			!strings.HasPrefix(lines[first], m.inset(m.theme.status("failed", "│")+" ")) ||
			!strings.Contains(ansi.Strip(lines[first]), "Некорректная") || m.profiles.page != "import" {
			t.Fatalf("error was not pinned above the footer separator: %q", lines)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.profiles.problem != "" {
		t.Fatal("stale import error persisted while editing")
	}
}

func TestProfileNameHeadingAlignsWithRows(t *testing.T) {
	for _, width := range []int{28, 84} {
		m := &teaModel{width: width}
		heading := ansi.Strip(m.profileColumns("", "Профиль", "Тип", "Задержка", false))
		row := ansi.Strip(m.profileColumns("connected", "Встроенный", "WARP", "240 мс", true))
		if ansi.StringWidth(strings.SplitN(heading, "Профиль", 2)[0]) != ansi.StringWidth(strings.SplitN(row, "Встроенный", 2)[0]) ||
			!strings.HasPrefix(row, stateMarker("connected", m.theme.colors)) {
			t.Fatalf("profile column misaligned at width %d: %q, %q", width, heading, row)
		}
	}
}
