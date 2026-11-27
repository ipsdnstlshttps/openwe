package ui

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type menuCommand struct {
	Name   string `json:"command"`
	Detail string `json:"detail"`
}

//go:embed commands.json
var commandManifest []byte

var commandRegistry = func() []menuCommand {
	var entries []menuCommand
	if err := json.Unmarshal(commandManifest, &entries); err != nil {
		panic(err)
	}
	return entries
}()

func visibleCommands(updates bool) []menuCommand {
	if updates {
		return commandRegistry
	}
	var commands []menuCommand
	for _, entry := range commandRegistry {
		if entry.Name != "/update" {
			commands = append(commands, entry)
		}
	}
	return commands
}

func (m *teaModel) commands() []menuCommand {
	state := statusText(m.state)
	input := string(m.input)
	transitioning := state == "processing" || state == "connecting" || state == "disconnecting"
	var matches []menuCommand
	for _, command := range visibleCommands(m.update.client.Available()) {
		if !strings.HasPrefix(command.Name, input) {
			continue
		}
		switch command.Name {
		case "/update":
			if m.update.found == nil && input != "/update" {
				continue
			}
		case "/connect":
			if m.busy || transitioning || state == "connected" || m.state == "waiting-vpn" {
				continue
			}
		case "/disconnect":
			if m.busy || state != "connected" && state != "connecting" && m.state != "waiting-vpn" {
				continue
			}
		}
		matches = append(matches, command)
	}
	return matches
}

func (m *teaModel) completionSuffix() string {
	input := string(m.input)
	if len(input) < 2 {
		return ""
	}
	for _, command := range m.commands() {
		if command.Name != input {
			return strings.TrimPrefix(command.Name, input)
		}
	}
	return ""
}

func (m *teaModel) menuChoices() []menuCommand {
	if !m.menuOpen {
		return nil
	}
	return m.commands()
}

func (m *teaModel) renderMenuRow(command menuCommand, width int, selected bool) string {
	commandWidth := width
	if width >= 32 {
		commandWidth = 19
	}
	label := padLabel(" "+command.Name, commandWidth)
	detail := padLabel(command.Detail, width-commandWidth)
	if selected {
		return m.theme.selected(label, "#c2b0f6", "#7054bf") +
			m.theme.selected(detail, "#aeb2c0", "#666b77")
	}
	return label + m.theme.subdued(detail)
}

func padLabel(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text)))
}
