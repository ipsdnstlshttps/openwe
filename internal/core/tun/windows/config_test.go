package windows

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"openwe/internal/core/tun"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"openwe/internal/profile"
)

func TestTUNConfigRoutes(t *testing.T) {
	warp, err := profile.Load("../../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	warpSplit := warp
	warpSplit.Routes, err = profile.LoadRoutes("../../../profile/default_routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	var dualConfig struct {
		Outbounds []map[string]any
	}
	if err := json.Unmarshal(warp.Xray, &dualConfig); err != nil {
		t.Fatal(err)
	}
	wg := dualConfig.Outbounds[0]["settings"].(map[string]any)
	wg["address"] = append(wg["address"].([]any), "2001:db8::2/128")
	peer := wg["peers"].([]any)[0].(map[string]any)
	peer["allowedIPs"] = append(peer["allowedIPs"].([]any), "::/0")
	dualWARP := warpSplit
	dualWARP.Xray, err = json.Marshal(dualConfig)
	if err != nil {
		t.Fatal(err)
	}

	remote, err := warp.XrayWARP()
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@edge.example:443?security=tls&type=ws&path=%2Ftest")
	if err != nil {
		t.Fatal(err)
	}
	vless := nodes[0].Entry.Profile
	vless.Routes = &profile.Routes{Text: "domain:tunnel.example\n203.0.113.0/24\n"}
	for _, tc := range []struct {
		name       string
		profile    profile.Profile
		peer       netip.Addr
		nativeIPv6 bool
		capture6   bool
		fallback6  bool
		dnsIPv4    bool
	}{
		{"full IPv4-only WARP on an IPv4 uplink", warp, remote.Remote.Addr(), false, true, false, true},
		{"split IPv4-only WARP on an IPv4 uplink", warpSplit, remote.Remote.Addr(), false, false, false, true},
		{"split dual-stack WARP on an IPv4 uplink", dualWARP, remote.Remote.Addr(), false, true, true, false},
		{"split dual-stack WARP on a dual-stack uplink", dualWARP, remote.Remote.Addr(), true, true, false, false},
		{"split VLESS on an IPv4 uplink", vless, netip.MustParseAddr("192.0.2.21"), false, true, true, false},
		{"split VLESS on an IPv6 uplink", vless, netip.MustParseAddr("2001:db8::21"), true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := buildTUNConfig(tc.profile, tc.peer, tc.nativeIPv6, "Ethernet Test")
			if err != nil {
				t.Fatal(err)
			}
			type routeRule struct {
				InboundTag  []string
				IP          []string
				Port        string
				OutboundTag string
				Network     string
				RuleTag     string
			}

			var cfg struct {
				DNS struct {
					Servers       []string
					QueryStrategy string
					Tag           string
				}
				Routing struct {
					Rules []routeRule
				}
				Inbounds []struct {
					Protocol string
					Settings struct {
						Name                   string
						Gateway, DNS           []string
						AutoSystemRoutingTable []netip.Prefix
						AutoOutboundsInterface string
						AutoSystemWfpBlockLeak []string
					}
				}
			}
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			if len(cfg.Inbounds) != 1 || cfg.Inbounds[0].Protocol != "tun" {
				t.Fatal("expected a single TUN inbound")
			}
			wantTag := "warp"
			if tc.profile.Type == "vless" {
				wantTag = "vless"
			}
			if !slices.Equal(cfg.DNS.Servers, []string{"https://1.1.1.1/dns-query", "https://1.0.0.1/dns-query"}) {
				t.Fatalf("unexpected DNS upstreams: %v", cfg.DNS.Servers)
			}
			if (cfg.DNS.QueryStrategy == "UseIPv4") != tc.dnsIPv4 {
				t.Errorf("unexpected DNS query strategy %q for IPv6 policy", cfg.DNS.QueryStrategy)
			}
			rules := cfg.Routing.Rules
			if len(rules) < 3 || cfg.DNS.Tag == "" || !slices.Equal(rules[1].InboundTag, []string{cfg.DNS.Tag}) ||
				rules[1].OutboundTag != wantTag || !slices.Equal(rules[2].InboundTag, []string{"egg-tun"}) ||
				!slices.Equal(rules[2].IP, []string{resolverAddress}) ||
				rules[2].Port != "53" || rules[2].OutboundTag != "egg-ipv4-dns" {
				t.Fatal("Windows resolver or its DoH upstream is not routed before user rules")
			}
			ipv6Fallback := slices.IndexFunc(rules, func(rule routeRule) bool {
				return slices.Equal(rule.IP, []string{"::/0"}) && rule.OutboundTag == wantTag
			})
			if (ipv6Fallback >= 0) != tc.fallback6 {
				t.Fatalf("unexpected IPv6 fallback rule index %d", ipv6Fallback)
			}
			if ipv6Fallback >= 0 {
				if ipv6Fallback != len(rules)-2 || rules[ipv6Fallback-1].RuleTag != "egg-warp-ip" ||
					rules[len(rules)-1].OutboundTag != "lan-direct" || rules[len(rules)-1].Network != "tcp,udp" {
					t.Fatal("IPv6 fallback must follow explicit rules and precede the direct default")
				}
			}

			settings := cfg.Inbounds[0].Settings
			wantAddresses := []string{addressIPv4}
			if tc.capture6 {
				wantAddresses = append(wantAddresses, addressIPv6)
			}
			if settings.Name != adapterName || settings.AutoOutboundsInterface != "Ethernet Test" ||
				!slices.Equal(settings.Gateway, wantAddresses) || !slices.Equal(settings.DNS, []string{resolverAddress}) ||
				!slices.Equal(settings.AutoSystemWfpBlockLeak, []string{"dns", "[2000::/3]:misconfigtun"}) {
				t.Fatalf("unexpected Windows inbound settings: %+v", settings)
			}
			captured := func(addr netip.Addr) bool {
				return slices.ContainsFunc(settings.AutoSystemRoutingTable, func(route netip.Prefix) bool {
					return route.Contains(addr)
				})
			}
			for _, value := range []string{"192.0.2.9", "203.0.113.20", "8.8.4.4", resolverAddress, tun.TunnelDNS[0], tun.TunnelDNS[1]} {
				if !captured(netip.MustParseAddr(value)) {
					t.Errorf("address %s is missing from TUN routing", value)
				}
			}
			for _, value := range []string{tc.peer.String(), "192.168.15.204", "10.1.1.1", "172.17.0.1", "169.254.1.2", "127.0.0.1", "224.0.0.251", "255.255.255.255", "fd00::1", "fe80::1", "ff02::fb", "::1"} {
				if captured(netip.MustParseAddr(value)) {
					t.Errorf("address %s should stay outside TUN", value)
				}
			}
			if captured(netip.MustParseAddr("2606:4700::1111")) != tc.capture6 ||
				captured(netip.MustParseAddr("64:ff9b::c000:201")) != tc.capture6 {
				t.Error("incorrect public IPv6 coverage")
			}
			if tc.profile.Type == "vless" {
				for _, want := range []string{`"address":"` + tc.peer.String() + `"`, `"serverName":"edge.example"`, `"host":"edge.example"`, `domain:tunnel.example`, `"outboundTag":"lan-direct"`} {
					if !strings.Contains(string(data), want) {
						t.Errorf("missing expected Xray configuration %s", want)
					}
				}
				if strings.Contains(string(data), `"sockopt":{"interface":`) {
					t.Error("an extra outbound interface binding may conflict with Xray TUN")
				}
			}
			if executable := os.Getenv("OPENWE_TEST_XRAY"); executable != "" {
				cmd := exec.CommandContext(t.Context(), executable, "run", "-test", "-c", "stdin:")
				cmd.Stdin = bytes.NewReader(data)
				if err := cmd.Run(); err != nil {
					t.Fatalf("Xray rejected Windows TUN configuration: %v", err)
				}
				t.Log("Xray accepted the generated configuration")
			}
		})
	}
}

func TestTUNConfigRejectsUnreachableOrConflictingPeer(t *testing.T) {
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@edge.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	for _, value := range []string{"", "127.0.0.1", "1.1.1.1", "198.18.8.2", "2001:db8::1"} {
		peer, _ := netip.ParseAddr(value)
		if _, err := buildTUNConfig(p, peer, false, "Ethernet Test"); err == nil {
			t.Errorf("accepted unavailable or conflicting peer %q", value)
		}
	}
}
