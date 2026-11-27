package ui

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/muesli/termenv"
)

//go:embed puff.json
var puffJSON []byte

type puffDesign struct {
	Sprite            []string
	Palettes          map[string][]string
	EasterEgg         string
	TerminalCellWidth int
	TerminalColumns   int
}

var puff = func() puffDesign {
	var design puffDesign
	if err := json.Unmarshal(puffJSON, &design); err != nil {
		panic(err)
	}
	return design
}()

func puffRows(state string, frame int, reaction bool, profile termenv.Profile) []string {
	palette := puff.Palettes[statusText(state)]
	if palette == nil {
		palette = puff.Palettes["disconnected"]
	}
	rows := make([]string, len(puff.Sprite))
	pixel := strings.Repeat(" ", puff.TerminalCellWidth)
	for y, row := range puff.Sprite {
		var line strings.Builder
		for x, cell := range row {
			if cell == '.' || profile == termenv.Ascii {
				line.WriteString(pixel)
				continue
			}
			index := int(cell - '0')
			switch {
			case reaction && index == 4 && statusText(state) == "connected":
				index = 2
			case reaction && index == 2 && statusText(state) == "failed":
				index = 0
			case state != "disconnecting" && frame >= 0 && index != 4 && (x+y+frame)%10 == 0:
				index = 0
			}
			color := palette[index]
			if state == "disconnecting" && frame >= 0 && frame < 9 {
				color = fadeColor(puff.Palettes["connected"][index], color, frame)
			}
			line.WriteString(colorize(pixel, color, true, profile))
		}
		rows[y] = line.String()
	}
	return rows
}

func fadeColor(from, to string, frame int) string {
	start, _ := strconv.ParseUint(from[1:], 16, 24)
	end, _ := strconv.ParseUint(to[1:], 16, 24)
	var result uint64
	for _, shift := range []uint{16, 8, 0} {
		a, b := (start>>shift)&255, (end>>shift)&255
		result |= ((a*uint64(9-frame) + b*uint64(frame)) / 9) << shift
	}
	return fmt.Sprintf("#%06x", result)
}

func colorize(text, hex string, background bool, profile termenv.Profile) string {
	if profile == termenv.Ascii {
		return text
	}
	color := profile.Color(hex)
	return fmt.Sprintf("\x1b[%sm%s%s", color.Sequence(background), text, Reset)
}

func terminalColors() termenv.Profile {
	if termenv.EnvNoColor() || os.Getenv("TERM") == "dumb" {
		return termenv.Ascii
	}
	if os.Getenv("TERM_PROGRAM") == "Apple_Terminal" {
		return termenv.TrueColor
	}
	return termenv.EnvColorProfile()
}

// PuffArtwork returns the stock sprite and its default color palette.
func PuffArtwork() ([]string, []string) {
	return puff.Sprite, puff.Palettes["connected"]
}
