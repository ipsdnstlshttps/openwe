package profile

import (
	"errors"
	"os"
	"path/filepath"
)

const GeneratedWARPFilename = "generated-xray.json"

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("не найдена папка настроек")
	}
	path := filepath.Join(dir, configDirectoryName)
	if configDirectoryName == "openwe" {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			// Existing installations keep their profiles and routing settings.
			previous := filepath.Join(dir, "openwater")
			if info, err := os.Stat(previous); err == nil && info.IsDir() {
				path = previous
			}
		}
	}
	return filepath.Join(path, "profile.json"), nil
}
