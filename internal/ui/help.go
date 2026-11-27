package ui

import "openwe/internal/release"

func helpLines(feed StatusFeed) []string {
	lines := []string{"Паф",
		"О приложении", "Openwe " + AppVersion, headerCoreLabel(feed), "Платформа: " + platformLabel(), "", "Команды"}
	for _, command := range visibleCommands(release.Configured().Available()) {
		lines = append(lines, command.Name+" — "+command.Detail)
	}
	return lines
}
