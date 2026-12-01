package profile

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRoutesParseDomainsAndAddresses(t *testing.T) {
	rules := Routes{Text: "\ufeff# comment\r\ndomain:Example.org.\n198.51.100.10/24 # subnet\n2001:db8::1\n"}
	domains, addresses, err := rules.Parse()
	if err != nil || !reflect.DeepEqual(domains, []string{"domain:example.org"}) ||
		!reflect.DeepEqual(addresses, []string{"198.51.100.0/24", "2001:db8::1"}) {
		t.Fatalf("domains=%v addresses=%v error=%v", domains, addresses, err)
	}
	rules.Text += "https://example.net"
	if _, _, err := rules.Parse(); err == nil || !strings.Contains(err.Error(), "строка 5") {
		t.Fatalf("expected a line number for an invalid rule: %v", err)
	}
}

func TestRoutesCreatesDefaultsAndPreservesEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.txt")
	if rules, err := LoadRoutes(path); err != nil || !strings.Contains(rules.Text, "domain:youtube.com") {
		t.Fatalf("missing default rules: %v", err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if rules, err := LoadRoutes(path); err != nil || rules.Text != "" {
		t.Fatalf("empty user file was not preserved: %v", err)
	}
}

func TestRulesEditorCanRepairInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.txt")
	const invalid = "https://example.org\n"
	if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	if draft, err := ReadRoutesText(path); draft != invalid || err != nil {
		t.Fatalf("could not load invalid draft for editing: %q, %v", draft, err)
	}
	if err := SaveRoutesText(path, "another invalid draft\n"); err == nil {
		t.Fatal("accepted invalid draft")
	}
	if draft, err := ReadRoutesText(path); draft != invalid || err != nil {
		t.Fatalf("rejected draft replaced the file: %q, %v", draft, err)
	}
	const corrected = "# corrected\ndomain:example.org\n"
	if err := SaveRoutesText(path, corrected); err != nil {
		t.Fatal(err)
	}
	if rules, err := LoadRoutes(path); err != nil || rules.Text != corrected {
		t.Fatalf("corrected rules were not persisted: %v", err)
	}
}

func TestDefaultRoutesCoverAIHostsWithoutVoice(t *testing.T) {
	domains, addresses, err := (Routes{Text: defaultRoutes}).Parse()
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"assets-proxy.anthropic.com", "domain:anthropic.com"},
		{"bridge.claudeusercontent.com", "domain:claudeusercontent.com"},
		{"gemini.google.com", "domain:gemini.google.com"},
		{"generativelanguage.googleapis.com", "domain:generativelanguage.googleapis.com"},
		{"ws.chatgpt.com", "domain:chatgpt.com"},
		{"files.oaiusercontent.com", "domain:oaiusercontent.com"},
		{"auth0.openai.com", "domain:openai.com"},
		{"codex-cloud-environments.chatgpt.com", "domain:chatgpt.com"},
	} {
		if !slices.Contains(domains, pair[1]) || !strings.HasSuffix(pair[0], strings.TrimPrefix(pair[1], "domain:")) {
			t.Fatalf("missing route for %s", pair[0])
		}
	}
	if len(addresses) > 32 || strings.Contains(defaultRoutes, "# ChatGPT Voice") || strings.Contains(defaultRoutes, "через WARP") {
		t.Fatal("default routes still include the Voice block or old rules heading")
	}
}

func TestDefaultRoutesCoverTelegramDesktopBootstrap(t *testing.T) {
	_, addresses, err := (Routes{Text: defaultRoutes}).Parse()
	if err != nil {
		t.Fatal(err)
	}
	// These are the built-in production DCs, including the IPv4 address
	// outside Telegram's published CIDR list.
	for _, address := range []string{
		"149.154.175.50", "149.154.167.51", "95.161.76.100",
		"149.154.175.100", "149.154.167.91", "149.154.171.5",
		"2001:b28:f23d:f001::a", "2001:67c:4e8:f002::a", "2001:b28:f23d:f003::a",
		"2001:67c:4e8:f004::a", "2001:b28:f23f:f005::a",
	} {
		ip := netip.MustParseAddr(address)
		if !slices.ContainsFunc(addresses, func(rule string) bool {
			prefix, err := netip.ParsePrefix(rule)
			return rule == address || err == nil && prefix.Contains(ip)
		}) {
			t.Errorf("missing Telegram Desktop DC %s", address)
		}
	}
}

func TestRefreshStandardRoutesPreservesCustomizedFiles(t *testing.T) {
	release056, _, _ := strings.Cut(defaultRoutes, "\n# AnyDesk\n")
	withoutGitHub, _, _ := strings.Cut(release056, "\n# GitHub\n")
	previous := strings.Replace(withoutGitHub, "\n95.161.76.100/32\n", "\n", 1)
	old, _, _ := strings.Cut(previous, "\n# Claude\n")
	const userVoice = "\n# ChatGPT Voice\n192.0.2.47/32\n"
	for _, test := range []struct {
		name, input, want string
	}{
		{"legacy default", "# Ресурсы, которые egg направляет через WARP.\n" + old, defaultRoutes},
		{"same defaults", defaultRoutes, defaultRoutes},
		{"0.1.56 defaults without stamp", release056, defaultRoutes},
		{"customized 0.1.56", release056 + userVoice, release056 + userVoice},
		{"previous defaults without stamp", previous, defaultRoutes},
		{"0.1.47 defaults without stamp", withoutGitHub, defaultRoutes},
		{"edited previous default", previous + userVoice, previous + userVoice},
		{"user-added Voice rule", defaultRoutes + userVoice, defaultRoutes + userVoice},
		{"user rules", old + "\n# Local\ndomain:example.net\n", old + "\n# Local\ndomain:example.net\n"},
		{"disabled", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "routes.txt")
			if err := os.WriteFile(path, []byte(test.input), 0600); err != nil {
				t.Fatal(err)
			}
			if err := RefreshStandardRoutes(path); err != nil {
				t.Fatal(err)
			}
			if text, err := ReadRoutesText(path); err != nil || text != test.want {
				t.Fatalf("rules migration mismatch: %v", err)
			}
		})
	}
}

func TestEditableDefaultsUpgradeOnlyUnchangedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example.txt")
	for _, text := range []string{"version one", "version two"} {
		if err := RefreshEditableDefault(path, text); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Fatalf("expected shipped file %q, got %q: %v", text, got, err)
		}
	}
	if err := os.WriteFile(path, []byte("local override"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RefreshEditableDefault(path, "version three"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "local override" {
		t.Fatalf("upgraded over an edited file: %q, %v", got, err)
	}
}
