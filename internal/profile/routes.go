package profile

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const maxRoutesSize = 16 * 1024
const maxRouteEntries = 1024

//go:embed default_routes.txt
var defaultRoutes string

type RouteLineError struct{ Line int }

func (e *RouteLineError) LineNumber() int { return e.Line }
func (e *RouteLineError) Error() string {
	return fmt.Sprintf("routes.txt, строка %d: нужен домен, IP или подсеть", e.Line)
}

// Routes contains the user rule text. The privileged helper parses it again
// before including any values in the Xray configuration.
type Routes struct {
	Text string `json:"text"`
}

func (r Routes) Parse() (domains, addresses []string, err error) {
	if len(r.Text) > maxRoutesSize {
		return nil, nil, errors.New("routes.txt больше 16 КиБ")
	}
	for i, line := range strings.Split(strings.TrimPrefix(r.Text, "\ufeff"), "\n") {
		value, _, _ := strings.Cut(line, "#")
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(domains)+len(addresses) >= maxRouteEntries {
			return nil, nil, fmt.Errorf("routes.txt: максимум %d правил", maxRouteEntries)
		}
		kind, target := classifyRoute(value)
		switch kind {
		case RouteAddress:
			addresses = append(addresses, target)
		case RouteDomain:
			domains = append(domains, "domain:"+target)
		default:
			return nil, nil, &RouteLineError{Line: i + 1}
		}
	}
	return domains, addresses, nil
}

type RouteKind uint8

const (
	RouteInvalid RouteKind = iota
	RouteDomain
	RouteAddress
)

// ClassifyRoute identifies a single rule value without comments.
func ClassifyRoute(value string) RouteKind {
	kind, _ := classifyRoute(value)
	return kind
}

func classifyRoute(value string) (RouteKind, string) {
	if addr, err := netip.ParseAddr(value); err == nil && addr.Zone() == "" {
		return RouteAddress, addr.String()
	}
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return RouteAddress, prefix.Masked().String()
	}
	value = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(value), "domain:"), ".")
	if !strings.Contains(value, ".") || !validRouteDomain(value) {
		return RouteInvalid, ""
	}
	return RouteDomain, value
}

func validRouteDomain(value string) bool {
	if len(value) > 253 {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func EnsureRoutesFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return errors.New("не удалось создать каталог routes.txt")
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	switch {
	case err == nil:
		_, writeErr := io.WriteString(out, defaultRoutes)
		closeErr := out.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(path)
			return errors.New("не удалось записать routes.txt")
		}
	case !os.IsExist(err):
		return errors.New("не удалось создать routes.txt")
	}
	return nil
}

func ReadRoutesText(path string) (string, error) {
	if err := EnsureRoutesFile(path); err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("routes.txt должен быть обычным файлом")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("не удалось открыть routes.txt")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("routes.txt должен быть обычным файлом")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxRoutesSize+1))
	if err != nil {
		return "", errors.New("не удалось прочитать routes.txt")
	}
	if len(data) > maxRoutesSize {
		return "", errors.New("файл routes.txt слишком большой")
	}
	return string(data), nil
}

func LoadRoutes(path string) (*Routes, error) {
	text, err := ReadRoutesText(path)
	if err != nil {
		return nil, err
	}
	routes := &Routes{Text: text}
	if _, _, err := routes.Parse(); err != nil {
		return nil, err
	}
	return routes, nil
}

func SaveRoutesText(path, text string) error {
	if _, _, err := (Routes{Text: text}).Parse(); err != nil {
		return err
	}
	if err := writeEditableFile(path, text); err != nil {
		return errors.New("не удалось сохранить routes.txt")
	}
	return nil
}

// RefreshStandardRoutes upgrades known defaults after the new client and helper
// are installed. A customized or disabled rules file belongs to the user.
func RefreshStandardRoutes(path string) error {
	text, err := ReadRoutesText(path)
	if err != nil {
		return err
	}
	updated := removeShippedVoiceRoutes(text)
	release056, _, _ := strings.Cut(defaultRoutes, "\n# AnyDesk\n")
	previousDefaults, _, _ := strings.Cut(release056, "\n# GitHub\n")
	legacyDefaults := strings.Replace(previousDefaults, "\n95.161.76.100/32\n", "\n", 1)
	original, _, _ := strings.Cut(legacyDefaults, "\n# Claude\n")
	normalized := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(updated, "\ufeff"), "\r\n", "\n"))
	for _, legacy := range []string{
		"# Ресурсы, которые egg направляет через WARP.",
		"# Ресурсы, которые Openwe направляет через WARP.",
	} {
		normalized = strings.TrimSpace(strings.TrimPrefix(normalized, legacy+"\n"))
	}
	normalized = strings.Replace(normalized, "# Telegram Desktop (core.telegram.org/resources/cidr.txt)", "# Telegram Desktop", 1)
	normalized = strings.Replace(normalized, "\n# ChatGPT\n", "\n# ChatGPT и Codex\n", 1)
	if normalized == strings.TrimSpace(original) || normalized == strings.TrimSpace(legacyDefaults) ||
		normalized == strings.TrimSpace(previousDefaults) || normalized == strings.TrimSpace(release056) ||
		normalized == strings.TrimSpace(defaultRoutes) ||
		isPreviousDefault(path, text) {
		if text != defaultRoutes {
			if err := SaveRoutesText(path, defaultRoutes); err != nil {
				return err
			}
		}
		return recordEditableDefault(path, defaultRoutes)
	}
	if updated == text {
		return nil
	}
	return SaveRoutesText(path, updated)
}

// Remove only the exact Voice block shipped by earlier builds. Keep any
// neighboring text and independently added overrides, even in edited files.
func removeShippedVoiceRoutes(text string) string {
	separator := "\n"
	heading := "\n# ChatGPT Voice\n"
	before, rest, found := strings.Cut(text, heading)
	if !found {
		separator = "\r\n"
		heading = "\r\n# ChatGPT Voice\r\n"
		before, rest, found = strings.Cut(text, heading)
	}
	if !found {
		return text
	}

	const voiceLength = 6980
	const voiceLines = 411
	const voiceHash = "36e10a10fa3a6181ff47a73efdd1efa9ca51212c44f8ebfb796a9161acb61e9d"
	length := voiceLength + (len(separator)-1)*(voiceLines-1)
	if len(rest) < length || (len(rest) > length && !strings.HasPrefix(rest[length:], separator)) {
		return text
	}
	hash := sha256.Sum256([]byte(strings.ReplaceAll(rest[:length], "\r\n", "\n")))
	if hex.EncodeToString(hash[:]) != voiceHash {
		return text
	}
	return before + rest[length:]
}
