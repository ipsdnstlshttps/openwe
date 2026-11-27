package ui

import (
	_ "embed"
	"encoding/json"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"openwe/internal/profile"
)

const maxPhrasesBytes = 64 * 1024
const puffPhrasesFilename = "puff_phrases.json"

//go:embed puff_phrases.json
var packagedPuffPhrases string

type puffPhraseSet map[string][]string

var defaultPuffPhrases = func() puffPhraseSet {
	var phrases puffPhraseSet
	if err := json.Unmarshal([]byte(packagedPuffPhrases), &phrases); err != nil {
		panic(err)
	}
	return phrases
}()

// EnsurePuffPhrases creates a user-editable copy without replacing local edits.
func EnsurePuffPhrases(dir string) error {
	return profile.RefreshEditableDefault(filepath.Join(dir, puffPhrasesFilename), packagedPuffPhrases)
}

func loadUserPuffPhrases() puffPhraseSet {
	path, err := profile.DefaultPath()
	if err != nil {
		return defaultPuffPhrases
	}
	return loadPuffPhrases(filepath.Join(filepath.Dir(path), puffPhrasesFilename))
}

func loadPuffPhrases(path string) puffPhraseSet {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPhrasesBytes {
		return defaultPuffPhrases
	}
	file, err := os.Open(path)
	if err != nil {
		return defaultPuffPhrases
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxPhrasesBytes+1))
	var custom puffPhraseSet
	if err != nil || len(data) > maxPhrasesBytes || json.Unmarshal(data, &custom) != nil {
		return defaultPuffPhrases
	}
	phrases := maps.Clone(defaultPuffPhrases)
	for state, lines := range custom {
		if _, known := phrases[state]; !known || len(lines) == 0 {
			continue
		}
		valid := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" && !strings.ContainsFunc(line, unicode.IsControl) {
				valid = append(valid, line)
			}
		}
		if len(valid) != 0 {
			phrases[state] = valid
		}
	}
	return phrases
}

func phraseState(state string) string {
	if state == "" {
		return "disconnected"
	}
	return statusText(state)
}

func (set puffPhraseSet) choose(state, previous string, intN func(int) int) string {
	phrases := set[state]
	if state == "connected" && intN(100) < 2 {
		phrases = set["rare"]
	}
	if len(phrases) == 0 {
		return ""
	}
	if excluded := slices.Index(phrases, previous); excluded >= 0 && len(phrases) > 1 {
		index := intN(len(phrases) - 1)
		if index >= excluded {
			index++
		}
		return phrases[index]
	}
	return phrases[intN(len(phrases))]
}

func (m *teaModel) choosePhrase(state string) {
	state = phraseState(state)
	if m.previousPhrases == nil {
		m.previousPhrases = make(map[string]string, len(m.puffPhrases))
	}
	m.phrase = m.puffPhrases.choose(state, m.previousPhrases[state], rand.IntN)
	m.previousPhrases[state] = m.phrase
}
