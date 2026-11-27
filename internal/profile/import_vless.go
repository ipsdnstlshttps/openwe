package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const MaxImportSize = 1024 * 1024
const maxImportNodes = 100

type ImportedNode struct {
	Entry   Entry
	Problem string
}

// ImportVLESS accepts pasted input or an explicit absolute local JSON path.
func ImportVLESS(input string) ([]ImportedNode, error) {
	if len(input) > MaxImportSize {
		return nil, errors.New("импорт больше 1 МиБ")
	}
	input = strings.TrimSpace(strings.TrimPrefix(input, "\ufeff"))
	switch {
	case strings.HasPrefix(input, "vless://"):
		entry, err := importVLESSURI(input)
		if err != nil {
			return nil, err
		}
		return []ImportedNode{{Entry: entry}}, nil
	case filepath.IsAbs(input) && filepath.Ext(input) == ".json":
		info, err := os.Stat(input)
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxImportSize {
			return nil, errors.New("не удалось открыть локальный JSON до 1 МиБ")
		}
		file, err := os.Open(input)
		if err != nil {
			return nil, errors.New("не удалось открыть локальный JSON")
		}
		defer file.Close()
		info, err = file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("для импорта нужен обычный файл")
		}
		data, err := io.ReadAll(io.LimitReader(file, MaxImportSize+1))
		if err != nil || len(data) > MaxImportSize {
			return nil, errors.New("не удалось прочитать локальный JSON до 1 МиБ")
		}
		return importVLESSJSON(bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\ufeff")))
	case strings.HasPrefix(input, "{"):
		return importVLESSJSON([]byte(input))
	default:
		return nil, errors.New("вставьте ссылку VLESS, Xray JSON или абсолютный путь к .json")
	}
}

func normalizeNetwork(network string) string {
	if network == "" || network == "tcp" {
		return "raw"
	}
	return network
}

func normalizeEndpoint(value string) string {
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Unmap().String()
	}
	return strings.ToLower(strings.TrimSuffix(value, "."))
}

func vlessEntry(name string, v VLESS) Entry {
	name = SafeName(name)
	if name == "" || strings.Contains(strings.ToLower(name), strings.ToLower(v.ID)) ||
		v.Encryption != "none" && strings.Contains(name, v.Encryption) ||
		strings.Contains(name, "://") {
		name = "Профиль VLESS"
	}
	v.Address = normalizeEndpoint(v.Address)
	v.ID = strings.ToLower(v.ID)
	if v.TLS != nil {
		v.TLS.ServerName = normalizeEndpoint(v.TLS.ServerName)
	}
	if v.Reality != nil {
		v.Reality.ServerName = normalizeEndpoint(v.Reality.ServerName)
		v.Reality.ShortID = strings.ToLower(v.Reality.ShortID)
	}
	return Entry{Name: name, Profile: Profile{Type: "vless", VLESS: &v}}
}

func importVLESSURI(input string) (Entry, error) {
	u, err := url.Parse(input)
	if err != nil || u.Scheme != "vless" || u.User == nil || u.Host == "" || u.Path != "" {
		return Entry{}, errors.New("некорректная ссылка VLESS")
	}
	if _, hasPassword := u.User.Password(); hasPassword {
		return Entry{}, errors.New("некорректные данные пользователя VLESS")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Entry{}, errors.New("некорректное кодирование параметров VLESS")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		return Entry{}, errors.New("в ссылке VLESS нужен допустимый порт")
	}
	get := func(key string) string {
		v := query.Get(key)
		delete(query, key)
		return v
	}
	for _, values := range query {
		if len(values) != 1 {
			return Entry{}, errors.New("параметры ссылки VLESS повторяются")
		}
	}
	v := VLESS{Address: u.Hostname(), Port: uint16(port), ID: u.User.Username(), Network: normalizeNetwork(get("type")), Security: get("security"), Flow: get("flow")}
	if _, supplied := query["encryption"]; supplied {
		v.Encryption = get("encryption")
	} else {
		v.Encryption = "none"
	}
	switch v.Security {
	case "tls":
		v.TLS = &VLESSTLS{ServerName: get("sni"), Fingerprint: get("fp")}
		if alpn := get("alpn"); alpn != "" {
			v.TLS.ALPN = strings.Split(alpn, ",")
		}
	case "reality":
		v.Reality = &VLESSReality{ServerName: get("sni"), Fingerprint: get("fp"), PublicKey: get("pbk"), ShortID: get("sid"), SpiderX: get("spx")}
	}
	switch v.Network {
	case "raw":
		if header := get("headerType"); header != "" && header != "none" {
			return Entry{}, errors.New("заголовки TCP в ссылке VLESS не поддерживаются")
		}
	case "ws":
		v.WS = &VLESSWS{Host: get("host"), Path: get("path")}
	case "grpc":
		v.GRPC = &VLESSGRPC{ServiceName: get("serviceName"), Authority: get("authority")}
		switch get("mode") {
		case "", "gun":
		case "multi":
			v.GRPC.MultiMode = true
		default:
			return Entry{}, errors.New("неподдерживаемый режим gRPC")
		}
	}
	if len(query) != 0 {
		return Entry{}, errors.New("ссылка содержит неподдерживаемые параметры VLESS")
	}
	if err := v.Validate(); err != nil {
		return Entry{}, err
	}
	return vlessEntry(u.Fragment, v), nil
}

func validImportJSON(data []byte) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	depth := 0
	for {
		token, err := d.Token()
		if err != nil {
			return err == io.EOF && depth == 0
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > 32 {
				return false
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

func importVLESSJSON(data []byte) ([]ImportedNode, error) {
	var source struct {
		Outbounds []json.RawMessage
	}
	if !validImportJSON(data) || json.Unmarshal(data, &source) != nil || len(source.Outbounds) > maxImportNodes {
		return nil, errors.New("некорректный Xray JSON или превышен предел импорта")
	}
	var result []ImportedNode
	seen := make(map[string]bool)
	for i, raw := range source.Outbounds {
		var envelope struct {
			Protocol string
			Tag      string
		}
		name := fmt.Sprintf("Узел %d", i+1)
		if json.Unmarshal(raw, &envelope) != nil {
			result = append(result, ImportedNode{Entry: Entry{Name: name}, Problem: "некорректный узел"})
			continue
		}
		switch envelope.Protocol {
		case "freedom", "blackhole":
			continue
		case "vless":
		default:
			result = append(result, ImportedNode{Entry: Entry{Name: name}, Problem: "поддерживаются только узлы VLESS"})
			continue
		}
		entry, err := importVLESSOutbound(raw)
		if err != nil {
			result = append(result, ImportedNode{Entry: Entry{Name: name}, Problem: err.Error()})
			continue
		}
		key, _ := json.Marshal(entry.Profile.VLESS)
		if seen[string(key)] {
			result = append(result, ImportedNode{Entry: Entry{Name: name}, Problem: "дубликат узла"})
			continue
		}
		seen[string(key)] = true
		result = append(result, ImportedNode{Entry: entry})
	}
	if len(result) == 0 {
		return nil, errors.New("в JSON нет узлов VLESS")
	}
	return result, nil
}

func strictImport(data []byte, value any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(value) == nil
}

type vlessJSONUser struct {
	ID         string
	Flow       string
	Encryption string
}

type vlessJSONEndpoint struct {
	Address string
	Port    uint16
}

func importVLESSOutbound(raw json.RawMessage) (Entry, error) {
	var outbound struct {
		Protocol       string
		Tag            string
		Settings       json.RawMessage
		StreamSettings json.RawMessage
	}
	if !strictImport(raw, &outbound) {
		return Entry{}, errors.New("цепочки и дополнительные настройки outbound не поддерживаются")
	}
	var settings struct {
		vlessJSONEndpoint
		vlessJSONUser
		VNext []struct {
			vlessJSONEndpoint
			Users []vlessJSONUser
		}
	}
	if !strictImport(outbound.Settings, &settings) {
		return Entry{}, errors.New("неподдерживаемые настройки пользователя или сервера")
	}
	if len(settings.VNext) != 0 {
		if len(settings.VNext) != 1 || len(settings.VNext[0].Users) != 1 || settings.Address != "" || settings.ID != "" ||
			settings.Flow != "" || settings.Encryption != "" || settings.Port != 0 {
			return Entry{}, errors.New("нужен один сервер и один пользователь в каждом outbound")
		}
		settings.vlessJSONEndpoint = settings.VNext[0].vlessJSONEndpoint
		settings.vlessJSONUser = settings.VNext[0].Users[0]
	}
	var stream struct {
		Network         string
		Security        string
		TLSSettings     *VLESSTLS
		RealitySettings *VLESSReality
		TCPSettings     *struct{}
		RAWSettings     *struct{}
		GRPCSettings    *VLESSGRPC
		WSSettings      *struct {
			Host    string
			Path    string
			Headers map[string]string
		}
	}
	if !strictImport(outbound.StreamSettings, &stream) {
		return Entry{}, errors.New("неподдерживаемые настройки транспорта или защиты")
	}
	network := normalizeNetwork(stream.Network)
	if network != "raw" && (stream.TCPSettings != nil || stream.RAWSettings != nil) {
		return Entry{}, errors.New("лишние настройки TCP")
	}
	v := VLESS{Address: settings.Address, Port: settings.Port, ID: settings.ID, Encryption: settings.Encryption,
		Flow: settings.Flow, Network: network, Security: stream.Security, TLS: stream.TLSSettings, Reality: stream.RealitySettings, GRPC: stream.GRPCSettings}
	if v.Security == "tls" && v.TLS == nil {
		v.TLS = &VLESSTLS{}
	}
	if ws := stream.WSSettings; ws != nil {
		host := ws.Host
		for name, header := range ws.Headers {
			if !strings.EqualFold(name, "Host") || header == "" || host != "" && host != header {
				return Entry{}, errors.New("неподдерживаемые заголовки WebSocket")
			}
			host = header
		}
		v.WS = &VLESSWS{Host: host, Path: ws.Path}
	}
	if err := v.Validate(); err != nil {
		return Entry{}, err
	}
	return vlessEntry(outbound.Tag, v), nil
}
