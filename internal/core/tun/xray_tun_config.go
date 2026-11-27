package tun

import (
	"encoding/json"
	"net/netip"
	"strings"

	"openwe/internal/profile"
)

var TunnelDNS = []string{"1.1.1.1", "1.0.0.1"}

var LocalIPv4 = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}
var LocalIPv6 = []string{"fc00::/7", "fe80::/10"}

type XrayTUNOptions struct {
	Inbound       map[string]any
	Peer          netip.Addr
	NativeIPv6    bool
	DisableIPv6   bool // The platform cannot configure IPv6 on this TUN.
	UserspaceWARP bool // Keep the WARP outbound from creating another system interface.
	// BindFreedom retains the explicit binding needed by the macOS WARP dialer.
	BindFreedom string
	// SystemDNS is the virtual resolver address announced by the platform.
	SystemDNS    netip.Addr
	DNSUpstreams []string
}

func BuildXrayTUNConfig(p profile.Profile, options XrayTUNOptions) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	var config map[string]any
	outboundTag, checkHost, supportsIPv6 := "warp", "www.cloudflare.com", true
	if p.Type == "vless" {
		outboundTag, checkHost = "vless", "cp.cloudflare.com"
		v := *p.VLESS
		if options.Peer.IsValid() {
			// Preserve the original TLS and HTTP names when dialing a pinned IP.
			if v.TLS != nil && v.TLS.ServerName == "" {
				tls := *v.TLS
				tls.ServerName = v.Address
				v.TLS = &tls
			}
			if v.WS != nil && v.WS.Host == "" {
				ws := *v.WS
				ws.Host = v.Address
				v.WS = &ws
			}
			v.Address = options.Peer.String()
		}
		config = map[string]any{
			"outbounds": []any{v.Outbound(outboundTag, v.Address)},
			"routing": map[string]any{"domainStrategy": "AsIs", "rules": []any{
				map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": outboundTag},
			}},
		}
	} else {
		warp, err := p.XrayWARP()
		if err != nil {
			return nil, err
		}
		supportsIPv6 = warp.FullIPv6
		config = warp.ProxyConfig(17890)
		if options.UserspaceWARP {
			for _, entry := range config["outbounds"].([]any) {
				outbound := entry.(map[string]any)
				if outbound["protocol"] == "wireguard" {
					var settings map[string]json.RawMessage
					if err := json.Unmarshal(outbound["settings"].(json.RawMessage), &settings); err != nil {
						return nil, err
					}
					settings["noKernelTun"] = json.RawMessage("true")
					outbound["settings"] = settings
				}
			}
		}
	}
	// The platform supplies the interface settings. DNS routing below is
	// shared by every system adapter that uses this Xray tunnel policy.
	delete(config, "dns")
	config["log"] = map[string]any{"loglevel": "debug"}
	const inboundTag = "egg-tun"
	config["inbounds"] = []any{map[string]any{
		"protocol": "tun", "tag": inboundTag, "settings": options.Inbound,
	}}
	if options.BindFreedom != "" && options.BindFreedom != "auto" {
		for _, entry := range config["outbounds"].([]any) {
			outbound := entry.(map[string]any)
			if outbound["protocol"] != "freedom" {
				continue
			}
			outbound["streamSettings"] = map[string]any{
				"sockopt": map[string]any{"interface": options.BindFreedom},
			}
		}
	}

	// The TUN's own egress controller already binds Freedom sockets. Adding
	// sockopt.interface here applies a second Darwin socket binding.
	direct := map[string]any{"protocol": "freedom", "tag": "lan-direct"}
	outbounds := config["outbounds"].([]any)
	if p.Routes == nil {
		config["outbounds"] = append(outbounds, direct)
	} else {
		// Xray uses the first outbound when no rule matches.
		config["outbounds"] = append([]any{direct}, outbounds...)
	}
	local := append(append([]string{}, LocalIPv4...), LocalIPv6...)
	routing := config["routing"].(map[string]any)
	rules := []any{map[string]any{"type": "field", "ip": local, "outboundTag": "lan-direct"}}
	if !supportsIPv6 {
		config["outbounds"] = append(config["outbounds"].([]any), map[string]any{
			"protocol": "blackhole", "tag": "blocked-ipv6",
		})
	}
	ipv6 := planIPv6(p.Routes != nil, options.NativeIPv6, supportsIPv6, !options.DisableIPv6)
	if options.SystemDNS.IsValid() || ipv6.DNSIPv4Only {
		const upstreamTag, dnsTag = "egg-upstream-dns", "egg-ipv4-dns"
		servers := options.DNSUpstreams
		if len(servers) == 0 {
			servers = TunnelDNS
		}
		dns := map[string]any{"servers": servers, "tag": upstreamTag}
		if ipv6.DNSIPv4Only {
			dns["queryStrategy"] = "UseIPv4"
		}
		config["dns"] = dns
		config["outbounds"] = append(config["outbounds"].([]any), map[string]any{
			"protocol": "dns", "tag": dnsTag,
		})
		rules = append(rules, map[string]any{"type": "field", "inboundTag": []string{upstreamTag}, "outboundTag": outboundTag})
		if options.SystemDNS.IsValid() {
			rules = append(rules, map[string]any{
				"type": "field", "inboundTag": []string{inboundTag}, "ip": []string{options.SystemDNS.String()},
				"port": "53", "outboundTag": dnsTag,
			})
		}
		if ipv6.DNSIPv4Only {
			rules = append(rules, map[string]any{"type": "field", "ip": TunnelDNS, "port": "53", "outboundTag": dnsTag})
		}
	}
	if p.Routes == nil {
		if !supportsIPv6 {
			rules = append(rules, map[string]any{"type": "field", "ip": []string{"::/0"}, "outboundTag": "blocked-ipv6"})
		}
		routing["rules"] = append(rules, routing["rules"].([]any)...)
	} else {
		domains, addresses, err := p.Routes.Parse()
		if err != nil {
			return nil, err
		}
		inbound := config["inbounds"].([]any)[0].(map[string]any)
		inbound["sniffing"] = map[string]any{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": true}
		// Keep system DNS and the readiness probe on the selected outbound.
		checkDomain := []string{"full:" + checkHost}
		serviceAndUserDomains := append(append([]string{}, checkDomain...), domains...)
		if !ipv6.DNSIPv4Only {
			rules = append(rules, map[string]any{"type": "field", "ip": TunnelDNS, "port": "53", "outboundTag": outboundTag})
		}
		if !supportsIPv6 {
			rules = append(rules, map[string]any{
				"type": "field", "ip": []string{"::/0"}, "domain": serviceAndUserDomains, "outboundTag": "blocked-ipv6",
			})
			var ipv4, ipv6 []string
			for _, value := range addresses {
				if strings.Contains(value, ":") {
					ipv6 = append(ipv6, value)
				} else {
					ipv4 = append(ipv4, value)
				}
			}
			if len(ipv6) > 0 {
				rules = append(rules, map[string]any{"type": "field", "ip": ipv6, "outboundTag": "blocked-ipv6"})
			}
			addresses = ipv4
		}
		rules = append(rules, map[string]any{"type": "field", "domain": checkDomain, "outboundTag": outboundTag})
		if len(domains) > 0 {
			rules = append(rules, map[string]any{"type": "field", "domain": domains, "outboundTag": outboundTag, "ruleTag": "egg-warp-domain"})
		}
		if len(addresses) > 0 {
			rules = append(rules, map[string]any{"type": "field", "ip": addresses, "outboundTag": outboundTag, "ruleTag": "egg-warp-ip"})
		}
		if ipv6.Fallback {
			rules = append(rules, map[string]any{"type": "field", "ip": []string{"::/0"}, "outboundTag": outboundTag})
		}
		routing["rules"] = append(rules, map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": "lan-direct"})
	}
	return json.Marshal(config)
}
