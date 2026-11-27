package linux

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"openwe/internal/core/tun"
	"os"
	"os/exec"
	"slices"
	"testing"

	"openwe/internal/profile"
)

func TestLinuxTUNUsesIndependentDNSAndCapturesPublicRoutes(t *testing.T) {
	warp, err := profile.Load("../../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	warpTransport, err := warp.XrayWARP()
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@peer.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	vless := nodes[0].Entry.Profile
	vless.Routes = &profile.Routes{Text: "service.example\n203.0.113.0/24\n"}
	for _, tc := range []struct {
		name              string
		profile           profile.Profile
		link              uplink
		tag               string
		dnsIPv4, fallback bool
	}{
		{"full WARP", warp, uplink{name: "eth0", peer: warpTransport.Remote.Addr(), ipv6: true}, "warp", true, false},
		{"rules VLESS on IPv4", vless, uplink{name: "eth0", peer: netip.MustParseAddr("192.0.2.9"), ipv6: true}, "vless", false, true},
		{"rules VLESS on dual stack", vless, uplink{name: "eth0", peer: netip.MustParseAddr("2001:db8::5"), ipv6: true, nativeIPv6: true}, "vless", false, false},
		{"rules VLESS without IPv6 support", vless, uplink{name: "eth0", peer: netip.MustParseAddr("192.0.2.9")}, "vless", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := buildTUNConfig(tc.profile, tc.link)
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				DNS struct {
					Servers            []string
					Tag, QueryStrategy string
				}
				Inbounds []struct {
					Tag      string
					Settings struct {
						Name, AutoOutboundsInterface string
						Gateway                      []string
						AutoSystemRoutingTable       []netip.Prefix
						AutoSystemDNSToGateway       bool
					}
				}
				Outbounds []struct {
					Protocol, Tag string
					Settings      struct{ NoKernelTun bool }
				}
				Routing struct {
					Rules []struct {
						InboundTag, IP    []string
						Port, OutboundTag string
					}
				}
			}
			if err := json.Unmarshal(data, &cfg); err != nil || len(cfg.Inbounds) != 1 {
				t.Fatal("invalid Linux TUN inbound")
			}
			in := cfg.Inbounds[0]
			if in.Settings.Name != interfaceName || !in.Settings.AutoSystemDNSToGateway || in.Settings.AutoOutboundsInterface != tc.link.name {
				t.Fatal("missing Linux interface, port routing or physical binding")
			}
			wantAddresses := []string{addressIPv4}
			if tc.link.ipv6 {
				wantAddresses = append(wantAddresses, addressIPv6)
			}
			if !slices.Equal(in.Settings.Gateway, wantAddresses) {
				t.Fatal("wrong TUN addresses")
			}
			captured := func(addr netip.Addr) bool {
				return slices.ContainsFunc(in.Settings.AutoSystemRoutingTable, func(prefix netip.Prefix) bool { return prefix.Contains(addr) })
			}
			for _, addr := range []netip.Addr{tc.link.peer, netip.MustParseAddr("192.168.15.204"), netip.MustParseAddr("198.18.8.2"), netip.MustParseAddr("ff02::1")} {
				if captured(addr) {
					t.Errorf("%s should not have an extra route through TUN", addr)
				}
			}
			if !captured(netip.MustParseAddr("8.8.8.8")) || captured(netip.MustParseAddr("2606:4700::1111")) != tc.link.ipv6 {
				t.Fatal("public route coverage does not match the kernel's enabled address families")
			}
			if !slices.Equal(cfg.DNS.Servers, tun.TunnelDNS) || cfg.DNS.Tag == "" {
				t.Fatal("system resolver depends on an unknown Xray DNS upstream")
			}
			if (cfg.DNS.QueryStrategy == "UseIPv4") != tc.dnsIPv4 {
				t.Fatalf("unexpected DNS strategy %q", cfg.DNS.QueryStrategy)
			}
			if tc.profile.Type == "xray-warp" && !slices.ContainsFunc(cfg.Outbounds, func(outbound struct {
				Protocol, Tag string
				Settings      struct{ NoKernelTun bool }
			}) bool {
				return outbound.Protocol == "wireguard" && outbound.Settings.NoKernelTun
			}) {
				t.Fatal("WARP must not create a separate kernel TUN")
			}
			var upstreamRule, virtualDNSRule, fallbackRule bool
			for _, rule := range cfg.Routing.Rules {
				fallbackRule = fallbackRule || slices.Equal(rule.IP, []string{"::/0"}) && rule.OutboundTag == tc.tag
				if slices.Contains(rule.InboundTag, cfg.DNS.Tag) && rule.OutboundTag == tc.tag {
					upstreamRule = true
				}
				if rule.Port == "53" && slices.Contains(rule.IP, "198.18.8.2") && slices.Contains(rule.InboundTag, in.Tag) {
					for _, outbound := range cfg.Outbounds {
						virtualDNSRule = virtualDNSRule || (outbound.Tag == rule.OutboundTag && outbound.Protocol == "dns")
					}
				}
			}
			if fallbackRule != tc.fallback {
				t.Fatal("unexpected IPv6 fallback rule")
			}
			if !upstreamRule || !virtualDNSRule {
				t.Fatal("systemd-resolved does not reach an explicit DNS outbound through the selected profile")
			}
			if executable := os.Getenv("OPENWE_TEST_XRAY"); executable != "" {
				cmd := exec.CommandContext(t.Context(), executable, "run", "-test", "-c", "stdin:")
				cmd.Stdin = bytes.NewReader(data)
				if err := cmd.Run(); err != nil {
					t.Fatalf("Xray rejected Linux TUN config: %v", err)
				}
				t.Log("Xray accepted the generated configuration")
			}
		})
	}
}
