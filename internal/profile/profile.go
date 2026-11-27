// Package profile reads Openwe connection profiles.
package profile

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

const maxSize = 64 * 1024

var ErrFormat = errors.New("нужен профиль Xray WARP в JSON")

// Profiles contain credentials and must never be formatted into logs.
type Profile struct {
	Routes *Routes         `json:"routes,omitempty"`
	Type   string          `json:"type"`
	Xray   json.RawMessage `json:"xray,omitempty"`
	VLESS  *VLESS          `json:"vless,omitempty"`
}

func Load(path string) (Profile, error) {
	f, err := os.Open(path)
	if err != nil {
		return Profile{}, errors.New("не удалось открыть файл профиля")
	}
	defer f.Close()
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		return Profile{}, errors.New("профиль должен быть обычным файлом")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		return Profile{}, errors.New("не удалось прочитать профиль или файл больше 64 КиБ")
	}
	return Parse(data)
}

func Parse(data []byte) (Profile, error) {
	if len(data) > maxSize {
		return Profile{}, ErrFormat
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	var kind struct{ Outbounds json.RawMessage }
	if json.Unmarshal([]byte(text), &kind) != nil {
		return Profile{}, ErrFormat
	}
	if len(kind.Outbounds) != 0 {
		p := Profile{Type: "xray-warp", Xray: json.RawMessage(text)}
		return p, p.Validate()
	}
	var p Profile
	if json.Unmarshal([]byte(text), &p) != nil {
		return Profile{}, ErrFormat
	}
	return p, p.Validate()
}

func (p Profile) Supported() bool {
	return p.Type == "xray-warp" || p.Type == "vless"
}

func (p Profile) Validate() error {
	if !p.Supported() {
		return ErrFormat
	}
	if p.Routes != nil {
		if _, _, err := p.Routes.Parse(); err != nil {
			return err
		}
	}
	if p.Type == "vless" {
		if p.VLESS == nil || len(p.Xray) != 0 {
			return errors.New("некорректный профиль VLESS")
		}
		return p.VLESS.Validate()
	}
	if p.VLESS != nil {
		return errors.New("некорректный профиль WARP")
	}
	_, err := p.XrayWARP()
	return err
}
