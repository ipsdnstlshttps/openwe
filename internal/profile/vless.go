package profile

import (
	"encoding/base64"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
)

var vlessUUID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
var shortID = regexp.MustCompile(`^(?:[a-fA-F0-9]{2}){0,8}$`)

type VLESS struct {
	Address    string        `json:"address"`
	Port       uint16        `json:"port"`
	ID         string        `json:"id"`
	Encryption string        `json:"encryption"`
	Flow       string        `json:"flow,omitempty"`
	Network    string        `json:"network"`
	Security   string        `json:"security"`
	TLS        *VLESSTLS     `json:"tls,omitempty"`
	Reality    *VLESSReality `json:"reality,omitempty"`
	WS         *VLESSWS      `json:"ws,omitempty"`
	GRPC       *VLESSGRPC    `json:"grpc,omitempty"`
}

type VLESSTLS struct {
	ServerName              string   `json:"serverName,omitempty"`
	Fingerprint             string   `json:"fingerprint,omitempty"`
	ALPN                    []string `json:"alpn,omitempty"`
	CipherSuites            string   `json:"cipherSuites,omitempty"`
	EnableSessionResumption bool     `json:"enableSessionResumption,omitempty"`
}

type VLESSReality struct {
	ServerName  string `json:"serverName"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	ShortID     string `json:"shortId"`
	SpiderX     string `json:"spiderX,omitempty"`
}

type VLESSWS struct {
	Host string `json:"host,omitempty"`
	Path string `json:"path,omitempty"`
}

type VLESSGRPC struct {
	ServiceName string `json:"serviceName"`
	Authority   string `json:"authority,omitempty"`
	MultiMode   bool   `json:"multiMode,omitempty"`
}

func safeField(value string, limit int) bool {
	return len(value) <= limit && !strings.ContainsFunc(value, unicode.IsControl)
}

func validEndpoint(name string) bool {
	if ip, err := netip.ParseAddr(name); err == nil {
		return ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast()
	}
	return validRouteDomain(strings.ToLower(strings.TrimSuffix(name, ".")))
}

func validVLESSEncryption(value string) bool {
	if value == "none" {
		return true
	}
	if !safeField(value, 4096) {
		return false
	}
	parts := strings.Split(value, ".")
	if len(parts) < 4 || parts[0] != "mlkem768x25519plus" {
		return false
	}
	switch parts[1] {
	case "native", "xorpub", "random":
	default:
		return false
	}
	if parts[2] != "0rtt" && parts[2] != "1rtt" {
		return false
	}
	for _, key := range parts[3:] {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(key)
		if err != nil || len(raw) != 32 && len(raw) != 1184 {
			return false
		}
	}
	return true
}

func (v VLESS) Validate() error {
	if !validEndpoint(v.Address) || v.Port == 0 || !vlessUUID.MatchString(v.ID) {
		return errors.New("некорректный адрес, порт или UUID VLESS")
	}
	if !validVLESSEncryption(v.Encryption) {
		return errors.New("неподдерживаемый формат шифрования VLESS")
	}
	if v.Flow != "" && (v.Flow != "xtls-rprx-vision" || v.Network != "raw") {
		return errors.New("Vision доступен только для TCP")
	}
	switch v.Security {
	case "tls":
		if v.TLS == nil || v.Reality != nil || len(v.TLS.ALPN) > 8 ||
			v.TLS.ServerName != "" && !validEndpoint(v.TLS.ServerName) ||
			!safeField(v.TLS.Fingerprint, 32) || !safeField(v.TLS.CipherSuites, 1024) {
			return errors.New("некорректные параметры TLS")
		}
		for _, alpn := range v.TLS.ALPN {
			if alpn == "" || !safeField(alpn, 32) {
				return errors.New("некорректный ALPN")
			}
		}
	case "reality":
		if v.Reality == nil || v.TLS != nil || v.Network != "raw" {
			return errors.New("REALITY поддерживается для TCP")
		}
		r := v.Reality
		key, err := base64.RawURLEncoding.Strict().DecodeString(r.PublicKey)
		if len(r.PublicKey) != 43 || err != nil || len(key) != 32 || !validEndpoint(r.ServerName) ||
			r.Fingerprint == "" || !safeField(r.Fingerprint, 32) || !shortID.MatchString(r.ShortID) ||
			!safeField(r.SpiderX, 1024) || r.SpiderX != "" && !strings.HasPrefix(r.SpiderX, "/") {
			return errors.New("некорректные параметры REALITY")
		}
	default:
		return errors.New("поддерживаются TLS и REALITY")
	}
	switch v.Network {
	case "raw":
		if v.WS == nil && v.GRPC == nil {
			return nil
		}
	case "ws":
		if v.WS != nil && v.GRPC == nil && safeField(v.WS.Host, 255) && safeField(v.WS.Path, 4096) &&
			(v.WS.Path == "" || strings.HasPrefix(v.WS.Path, "/")) {
			return nil
		}
	case "grpc":
		if v.GRPC != nil && v.WS == nil && safeField(v.GRPC.ServiceName, 512) && safeField(v.GRPC.Authority, 255) {
			return nil
		}
	}
	return errors.New("неподдерживаемые параметры транспорта VLESS")
}

// Outbound builds only the connection. Callers own routing, DNS and inbounds.
func (v VLESS) Outbound(tag, address string) map[string]any {
	stream := map[string]any{"network": v.Network, "security": v.Security}
	if v.TLS != nil {
		stream["tlsSettings"] = v.TLS
	}
	if v.Reality != nil {
		stream["realitySettings"] = v.Reality
	}
	if v.WS != nil {
		stream["wsSettings"] = v.WS
	}
	if v.GRPC != nil {
		stream["grpcSettings"] = v.GRPC
	}
	return map[string]any{
		"protocol": "vless", "tag": tag,
		"settings":       map[string]any{"address": address, "port": v.Port, "id": v.ID, "encryption": v.Encryption, "flow": v.Flow},
		"streamSettings": stream,
	}
}
