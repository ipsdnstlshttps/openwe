package ui

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"

	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestPuffPhraseLibrary(t *testing.T) {
	counts := map[string]int{"processing": 17, "connecting": 15, "connected": 25, "failed": 18, "disconnecting": 10, "disconnected": 18}
	random := rand.New(rand.NewPCG(1, 2))
	for state, count := range counts {
		phrases := defaultPuffPhrases[state]
		if len(phrases) != count {
			t.Fatalf("%s: got %d phrases, want %d", state, len(phrases), count)
		}
		last := ""
		seen := make(map[string]bool)
		for i := 0; i < 1000; i++ {
			next := defaultPuffPhrases.choose(state, last, random.IntN)
			if next == last || !slices.Contains(phrases, next) && (state != "connected" || !slices.Contains(defaultPuffPhrases["rare"], next)) {
				t.Fatalf("%s: invalid choice %q after %q", state, next, last)
			}
			seen[next] = true
			last = next
		}
		for _, phrase := range phrases {
			if !seen[phrase] {
				t.Fatalf("%s: phrase %q was never chosen", state, phrase)
			}
		}
	}
	if len(defaultPuffPhrases["rare"]) != 13 {
		t.Fatal("unexpected number of rare phrases")
	}
}

func TestPuffRareChance(t *testing.T) {
	rare := 0
	for roll := 0; roll < 100; roll++ {
		rolls := 0
		got := defaultPuffPhrases.choose("connected", defaultPuffPhrases["rare"][0], func(n int) int {
			if n == 100 {
				rolls++
				return roll
			}
			return 0
		})
		if rolls != 1 {
			t.Fatalf("got %d probability checks for one selection", rolls)
		}
		if slices.Contains(defaultPuffPhrases["rare"], got) {
			rare++
			if got == defaultPuffPhrases["rare"][0] {
				t.Fatal("rare phrase repeated")
			}
		}
	}
	if rare != 2 {
		t.Fatalf("got %d rare choices, want 2", rare)
	}
}

func TestPuffPhraseFollowsStateOnly(t *testing.T) {
	feed := &acceptanceFeed{state: "preparing"}
	m := newTeaModel(context.Background(), nil, feed)
	phrase := m.phrase
	if !slices.Contains(defaultPuffPhrases["processing"], phrase) {
		t.Fatalf("unexpected initial phrase %q", phrase)
	}
	m.Update(tickMsg(time.Now()))
	m.Update(tea.WindowSizeMsg{Width: 26, Height: 14})
	m.executeCommand("/")
	m.View()
	for _, cmd := range []string{"/logs", "/rules", "/puff"} {
		m.executeCommand(cmd)
		if cmd == "/puff" && strings.Contains(ansi.Strip(m.View()), phrase) {
			t.Fatal("status phrase appeared in /puff")
		}
		m.leaveScreen()
	}
	feed.state = "processing"
	m.Update(tickMsg(time.Now()))
	if m.phrase != phrase {
		t.Fatal("phrase changed without a visible state transition")
	}
	feed.state = "connecting"
	m.Update(tickMsg(time.Now()))
	feed.state = "preparing"
	m.Update(tickMsg(time.Now()))
	if m.phrase == phrase {
		t.Fatal("last processing phrase repeated")
	}
}

func TestLongPuffPhraseKeepsLayout(t *testing.T) {
	m := &teaModel{width: 26, height: 14, state: "failed", phrases: true}
	m.phrase = "Я старался.."
	short, _, _, _ := m.dashboard()
	m.phrase = "Моя рыбная компетенция исчерпана.."
	long, _, _, _ := m.dashboard()
	if len(short) != len(long) || !strings.Contains(strings.Join(long, "\n"), "…") {
		t.Fatal("long phrase changed the layout or was not shortened")
	}
	for i := range long {
		if ansi.StringWidth(long[i]) > m.width {
			t.Fatalf("row %d overflows the viewport", i)
		}
		if strings.Contains(short[i], ">") && short[i] != long[i] {
			t.Fatal("command prompt moved")
		}
	}
}

func TestPuffPhrasesLoadFromSeparateFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, puffPhrasesFilename)
	if err := EnsurePuffPhrases(dir); err != nil {
		t.Fatal(err)
	}
	builtin, err := os.ReadFile(file)
	if err != nil || string(builtin) != packagedPuffPhrases {
		t.Fatalf("missing initial phrases: %v", err)
	}
	custom := `{"connected":["Привет, Паф!"],"failed":["\u001b[3m"],"unknown":["unused"]}`
	if err := os.WriteFile(file, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePuffPhrases(dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(file)
	if err != nil || string(after) != custom {
		t.Fatal("upgrade replaced custom phrases")
	}
	phrases := loadPuffPhrases(file)
	if !slices.Equal(phrases["connected"], []string{"Привет, Паф!"}) ||
		!slices.Equal(phrases["failed"], defaultPuffPhrases["failed"]) || len(phrases["unknown"]) != 0 {
		t.Fatal("custom phrase override or safe fallback failed")
	}
	if err := os.WriteFile(file, []byte("{broken JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loadPuffPhrases(file)["connected"], defaultPuffPhrases["connected"]) {
		t.Fatal("invalid JSON did not fall back to the shipped phrases")
	}
}
