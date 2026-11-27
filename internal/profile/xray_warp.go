package profile

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

type XrayWARP struct {
	FullIPv6  bool
	Remote    netip.AddrPort
	outbounds []any
	dns       json.RawMessage
}

func (p Profile) XrayWARP() (XrayWARP, error) {
	var parsed XrayWARP
	reject := errors.New("неподдерживаемый формат Xray WireGuard + freedom.noises")
	var config struct {
		DNS       json.RawMessage
		Outbounds []struct {
			Protocol, Tag  string
			Settings       json.RawMessage
			StreamSettings struct{ Sockopt struct{ DialerProxy string } }
		}
	}
	if len(p.Xray) > maxSize || json.Unmarshal(p.Xray, &config) != nil || len(config.Outbounds) != 2 {
		return parsed, reject
	}
	var wireguard, transport json.RawMessage
	var detour, tag string
	for _, o := range config.Outbounds {
		switch o.Protocol {
		case "wireguard":
			wireguard, detour = o.Settings, o.StreamSettings.Sockopt.DialerProxy
		case "freedom":
			transport, tag = o.Settings, o.Tag
		}
	}
	if len(wireguard) == 0 || len(transport) == 0 || detour == "" || detour != tag {
		return parsed, reject
	}
	var wg struct {
		SecretKey string
		Address   []netip.Prefix
		MTU       int
		Peers     []struct {
			Endpoint   string
			PublicKey  string
			AllowedIPs []netip.Prefix
			KeepAlive  uint16
		}
	}
	decoder := json.NewDecoder(strings.NewReader(string(wireguard)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&wg) != nil || !validWireGuardKey(wg.SecretKey) || len(wg.Peers) != 1 ||
		len(wg.Address) == 0 || wg.MTU < 576 || wg.MTU > 65535 {
		return parsed, reject
	}
	peer := wg.Peers[0]
	remote, err := netip.ParseAddrPort(peer.Endpoint)
	if err != nil || !remote.Addr().Is4() || remote.Port() == 0 ||
		!validWireGuardKey(peer.PublicKey) || len(peer.AllowedIPs) == 0 {
		return parsed, reject
	}
	var freedom struct {
		DomainStrategy string
		Noises         []struct{ Type, Packet, Delay string }
	}
	decoder = json.NewDecoder(strings.NewReader(string(transport)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&freedom) != nil || (freedom.DomainStrategy != "" && freedom.DomainStrategy != "AsIs") ||
		len(freedom.Noises) == 0 || len(freedom.Noises) > 32 {
		return parsed, reject
	}
	for _, n := range freedom.Noises {
		_, _, ok := warpInterval(n.Delay, 1000)
		if !ok {
			return parsed, reject
		}
		switch n.Type {
		case "hex":
			packet, err := hex.DecodeString(n.Packet)
			if err != nil || len(packet) == 0 || len(packet) > 65507 {
				return parsed, reject
			}
		case "rand":
			min, _, ok := warpInterval(n.Packet, 65507)
			if !ok || min == 0 {
				return parsed, reject
			}
		default:
			return parsed, reject
		}
	}
	for _, address := range wg.Address {
		if !address.Addr().Is6() || address.Addr().Is4In6() {
			continue
		}
		for _, allowed := range peer.AllowedIPs {
			if allowed == netip.MustParsePrefix("::/0") {
				parsed.FullIPv6 = true
				break
			}
		}
	}
	parsed.Remote = remote
	parsed.dns = config.DNS
	parsed.outbounds = []any{
		map[string]any{"protocol": "wireguard", "tag": "warp", "settings": wireguard,
			"streamSettings": map[string]any{"sockopt": map[string]any{"dialerProxy": "noise-out"}}},
		map[string]any{"protocol": "freedom", "tag": "noise-out", "settings": transport},
	}
	return parsed, nil
}

func (p XrayWARP) ProxyConfig(port uint16) map[string]any {
	config := map[string]any{
		"log": map[string]any{"loglevel": "info"},
		"inbounds": []any{map[string]any{
			"protocol": "socks", "tag": "local", "listen": "127.0.0.1", "port": port,
			"settings": map[string]any{"auth": "noauth", "udp": true},
		}},
		"outbounds": p.outbounds,
		"routing": map[string]any{"domainStrategy": "AsIs", "rules": []any{
			map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": "warp"},
		}},
	}
	if len(p.dns) > 0 {
		config["dns"] = p.dns
	}
	return config
}

func warpInterval(value string, limit int) (int, int, bool) {
	if value == "" {
		return 0, 0, true
	}
	first, last, ok := strings.Cut(value, "-")
	if !ok {
		last = first
	}
	a, e1 := strconv.Atoi(first)
	b, e2 := strconv.Atoi(last)
	return a, b, e1 == nil && e2 == nil && a >= 0 && b >= a && b <= limit
}

func (p Profile) XrayProxyConfig(port uint16) (map[string]any, error) {
	if p.Type == "vless" {
		if err := p.Validate(); err != nil {
			return nil, err
		}
		return map[string]any{
			"log": map[string]any{"loglevel": "warning"},
			"inbounds": []any{map[string]any{
				"protocol": "socks", "tag": "local", "listen": "127.0.0.1", "port": port,
				"settings": map[string]any{"auth": "noauth", "udp": true},
			}},
			"outbounds": []any{p.VLESS.Outbound("vless", p.VLESS.Address)},
		}, nil
	}
	warp, err := p.XrayWARP()
	if err != nil {
		return nil, err
	}
	return warp.ProxyConfig(port), nil
}

func validWireGuardKey(value string) bool {
	key, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(key) == 32
}
