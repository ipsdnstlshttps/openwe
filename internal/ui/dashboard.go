package ui

import (
	_ "embed"
	"encoding/json"
	"math/rand/v2"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

const dashboardName = "Openwe"

type dashboardLayout struct {
	rows             []string
	statusX, statusY int
	statusWidth      int
}

type dashboardTheme struct {
	colors termenv.Profile
	light  bool
}

func (t dashboardTheme) subdued(text string) string {
	return t.status("disconnected", text)
}

func (t dashboardTheme) accent(text string) string {
	if t.light {
		return colorize(text, "#7054bf", false, t.colors)
	}
	return colorize(text, "#c2b0f6", false, t.colors)
}

func (t dashboardTheme) divider(text string) string {
	if t.light {
		return colorize(text, "#b8bbc6", false, t.colors)
	}
	return colorize(text, "#555967", false, t.colors)
}

func (t dashboardTheme) selected(text, dark, light string) string {
	if t.colors == termenv.Ascii {
		return "\x1b[7m" + text + Reset
	}
	background := "#2c303b"
	if t.light {
		background, dark = "#eeedf5", light
	}
	return "\x1b[" + t.colors.Color(background).Sequence(true) + ";" +
		t.colors.Color(dark).Sequence(false) + "m" + text + Reset
}

func terminalMargin(width int) int {
	if width >= 30 {
		return 1
	}
	return 0
}

type terminalStatusStyle struct {
	Marker, ASCII, Dark, Light string
}

//go:embed terminal_styles.json
var terminalStylesJSON []byte

var terminalStyles = func() map[string]terminalStatusStyle {
	var styles map[string]terminalStatusStyle
	if err := json.Unmarshal(terminalStylesJSON, &styles); err != nil {
		panic(err)
	}
	return styles
}()

func statusStyle(state string) terminalStatusStyle {
	switch statusText(state) {
	case "connected":
		return terminalStyles["success"]
	case "failed":
		return terminalStyles["failure"]
	case "disconnected":
		return terminalStyles["idle"]
	case "waiting":
		return terminalStyles["waiting"]
	default:
		return terminalStyles["active"]
	}
}

func stateMarker(status string, profile termenv.Profile) string {
	style := statusStyle(status)
	if profile == termenv.Ascii {
		return style.ASCII
	}
	return style.Marker
}

var connectingDark, connectingLight = statusColors("connecting")

func statusColors(state string) (dark, light string) {
	style := statusStyle(state)
	return style.Dark, style.Light
}

func (t dashboardTheme) status(state, text string) string {
	dark, light := statusColors(state)
	if t.light {
		dark = light
	}
	return colorize(text, dark, false, t.colors)
}

func layoutDashboard(width, height int, theme dashboardTheme, state, phrase string, frame int, reaction bool) dashboardLayout {
	return layoutDashboardHeader(width, height, theme, state, statusText(state), phrase, frame, reaction)
}

func layoutDashboardHeader(width, height int, theme dashboardTheme, state, label, phrase string, frame int, reaction bool) dashboardLayout {
	if label == "" {
		label = "disconnected"
	}
	status := stateMarker(state, theme.colors) + " " + label
	margin := strings.Repeat(" ", terminalMargin(width))
	prefix, sprite := margin, []string(nil)
	padding := 0
	if width >= 36 && height >= 10 && theme.colors != termenv.Ascii {
		sprite = puffRows(state, frame, reaction, theme.colors)
		prefix += strings.Repeat(" ", puff.TerminalColumns+2)
		padding = 1
	}
	span := len(prefix)
	labels := []string{"\x1b[1m" + dashboardName + Reset}
	x, y := span, padding
	if (len(sprite) == 0 || width >= 43) && width >= span+len(dashboardName)+1+ansi.StringWidth(status) {
		x += len(dashboardName) + 1
		labels[0] += " " + theme.status(state, status)
	} else {
		y++
		labels = append(labels, theme.status(state, status))
	}
	if phrase != "" && height > y+2 {
		line := ansi.Truncate(phrase, max(1, width-span-terminalMargin(width)), "…")
		labels = append(labels, theme.subdued(line))
	}
	rows := make([]string, max(len(sprite), padding+len(labels)))
	for i := range rows {
		lead := prefix
		if i < len(sprite) {
			lead = margin + sprite[i] + "  "
		}
		rows[i] = lead
		if j := i - padding; j >= 0 && j < len(labels) {
			rows[i] += ansi.Truncate(labels[j], max(0, width-span), "")
		}
	}
	// At very small heights prioritize the status and command input.
	if height <= y+1 {
		rows, y, x = []string{theme.status(state, status)}, 0, 0
	}
	return dashboardLayout{rows: rows, statusX: x, statusY: y, statusWidth: ansi.StringWidth(status)}
}

// DashboardBanner is a static rendering of the interactive header.
func DashboardBanner(state string) string {
	layout := layoutDashboard(80, 24, dashboardTheme{colors: terminalColors()}, state, loadUserPuffPhrases().choose(phraseState(state), "", rand.IntN), -1, false)
	return strings.Join(layout.rows, "\n") + "\n\n"
}
