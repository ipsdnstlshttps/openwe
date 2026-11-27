//go:build darwin

package macos

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"testing"

	"openwe/internal/profile"
)

func TestXrayDarwinUsesAddressAfterGateway(t *testing.T) {
	if xrayLocalAddress.String() != "198.18.8.2" {
		t.Fatalf("unexpected local address: %s", xrayLocalAddress)
	}

}

func TestXrayWorkerWaitsForCompleteStartedMarker(t *testing.T) {
	ready := make(chan struct{})
	worker := xrayWorkerLog{control: &bytes.Buffer{}, ready: ready}
	worker.Write([]byte("Xray 26.11.9 (Xray, Penetrates Everything.)\n[Warning] core: Xray 26.11.9 star"))
	select {
	case <-ready:
		t.Fatal("worker reported ready before Xray finished startup")
	default:
	}
	worker.Write([]byte("ted\n[Warning] core: Xray 26.11.9 started\n"))
	select {
	case <-ready:
	default:
		t.Fatal("Xray readiness marker not recognised")
	}
}

func TestXrayTUNOnlyForwardsHandshakeMarkers(t *testing.T) {
	var control bytes.Buffer
	worker := xrayWorkerLog{control: &control}
	for _, fragment := range []string{
		"private marker 192.0.2.1:500; Sending hand",
		"shake initiation\nSending handshake initiation\n",
		"Handshake did not complete\nReceived handshake response\n",
		"other output",
	} {
		worker.Write([]byte(fragment))
	}
	want := xrayWireGuardMarkers[0] + xrayWireGuardMarkers[0] + xrayWireGuardMarkers[2] + xrayWireGuardMarkers[1]
	if got := control.String(); got != want {
		t.Fatalf("unexpected filtered stream: %q", got)
	}
	var parent diagnostics
	for _, b := range control.Bytes() {
		parent.Write([]byte{b})
	}
	if parent.wireGuardEvents != [3]int{2, 1, 1} {
		t.Fatalf("unexpected handshake counters: %v", parent.wireGuardEvents)
	}
}

func TestXrayTUNBindsWireGuardToPhysicalPeerRoute(t *testing.T) {
	p, err := profile.Load("../../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	iface, err := xrayPhysicalInterface(ctx, p, func(_ context.Context, address string) (string, error) {
		if address != "192.0.2.1" {
			t.Fatalf("lookup used %q instead of the peer address", address)
		}
		return "en8", nil
	})
	if err != nil || iface != "en8" {
		t.Fatalf("physical route rejected: %v", err)
	}
	if _, err := xrayPhysicalInterface(ctx, p, func(context.Context, string) (string, error) {
		return "utun1025", nil
	}); err == nil {
		t.Fatal("peer route through a VPN accepted")
	}
	data, err := buildXrayTUNConfig(p, iface)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"autoOutboundsInterface":"en8"`)) || !bytes.Contains(data, []byte(`"interface":"en8"`)) {
		t.Fatal("physical interface binding missing")
	}
	directRule := []byte(`{"ip":["10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","169.254.0.0/16","fc00::/7","fe80::/10"],"outboundTag":"lan-direct","type":"field"}`)
	blockRule := []byte(`"outboundTag":"blocked-ipv6"`)
	if directIndex, blockIndex := bytes.Index(data, directRule), bytes.Index(data, blockRule); directIndex < 0 || blockIndex <= directIndex {
		t.Fatal("LAN direct rule must precede public IPv6 blocking")
	}
	if !bytes.Contains(data, []byte(`{"protocol":"freedom","tag":"lan-direct"}`)) {
		t.Fatal("LAN direct must rely on the TUN egress binding")
	}
}

func TestIPv4RoutesExcludeOnlyWireGuardPeer(t *testing.T) {
	for _, address := range []string{"192.0.2.1", "10.0.0.128", "0.0.0.0", "255.255.255.255"} {
		peer := netip.MustParseAddr(address)
		prefixes := make([]netip.Prefix, 0, 32)
		var covered uint64
		for _, route := range ipv4RoutesExcept(peer) {
			prefix := netip.MustParsePrefix(route)
			if prefix.Contains(peer) {
				t.Fatalf("peer %s goes through TUN via %s", peer, prefix)
			}
			for _, existing := range prefixes {
				if existing.Overlaps(prefix) {
					t.Fatalf("overlap between %s and %s", prefix, existing)
				}
			}
			prefixes = append(prefixes, prefix)
			covered += uint64(1) << (32 - prefix.Bits())
		}
		if covered != 1<<32-1 {
			t.Fatalf("covered %d addresses instead of all IPv4 except peer", covered)
		}
	}
}

func TestXraySystemRoutesLeaveLANAndPeerToDarwin(t *testing.T) {
	routes := xraySystemRoutes(netip.MustParseAddr("162.159.192.1"))
	for _, tc := range []struct {
		address string
		inTUN   bool
	}{
		{"192.168.15.204", false}, {"10.0.0.1", false}, {"172.31.255.255", false},
		{"169.254.0.1", false}, {"fd00::1", false}, {"fe80::1", false},
		{"162.159.192.1", false}, {"162.159.192.2", true}, {"192.169.0.1", true},
		{"0.0.0.0", false}, {"::", false},
		{"1.1.1.1", true}, {"77.88.8.8", true}, {"2606:4700:4700::1111", true},
		{"64:ff9b::c000:201", true},
	} {
		address := netip.MustParseAddr(tc.address)
		found := false
		for _, route := range routes {
			if netip.MustParsePrefix(route).Contains(address) {
				found = true
				break
			}
		}
		if found != tc.inTUN {
			t.Errorf("%s: routed into TUN = %v, want %v", address, found, tc.inTUN)
		}
	}
}

func TestXraySplitRoutesPreserveWarpReadinessAndDirectDefault(t *testing.T) {
	p, err := profile.Load("../../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	p.Routes = &profile.Routes{Text: "# example\ndomain:example.org\n203.0.113.0/24\n2001:db8::/48\n"}
	data, err := buildXrayTUNConfigWithIPv6(p, "en8", true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"outbounds":[{"protocol":"freedom","tag":"lan-direct"}`)) {
		t.Fatal("direct must be first for Xray's implicit fallback")
	}
	warpMatch := bytes.Index(data, []byte(`{"ip":["203.0.113.0/24"],"outboundTag":"warp","ruleTag":"egg-warp-ip","type":"field"}`))
	directMatch := bytes.Index(data, []byte(`{"network":"tcp,udp","outboundTag":"lan-direct","type":"field"}`))
	if warpMatch < 0 || directMatch <= warpMatch {
		t.Fatal("explicit WARP matches must precede the direct catch-all")
	}
	for _, fragment := range []string{
		`"routeOnly":true`,
		`{"ip":["1.1.1.1","1.0.0.1"],"outboundTag":"warp","port":"53","type":"field"}`,
		`{"domain":["domain:example.org"],"outboundTag":"warp","ruleTag":"egg-warp-domain","type":"field"}`,
		`{"ip":["203.0.113.0/24"],"outboundTag":"warp","ruleTag":"egg-warp-ip","type":"field"}`,
		`{"domain":["full:www.cloudflare.com","domain:example.org"],"ip":["::/0"],"outboundTag":"blocked-ipv6","type":"field"}`,
		`{"ip":["2001:db8::/48"],"outboundTag":"blocked-ipv6","type":"field"}`,
		`{"network":"tcp,udp","outboundTag":"lan-direct","type":"field"}`,
	} {
		if !bytes.Contains(data, []byte(fragment)) {
			t.Errorf("missing config fragment %s", fragment)
		}
	}
	if bytes.Contains(data, []byte(`{"ip":["::/0"],"outboundTag":"blocked-ipv6","type":"field"}`)) {
		t.Fatal("split routes block unrelated IPv6 destinations")
	}
	if bytes.Contains(data, []byte(`{"network":"tcp,udp","outboundTag":"warp"`)) {
		t.Fatal("split routes retained the blanket WARP rule")
	}
}

func TestSplitRoutesUseIPv4DNSOnIPv4OnlyUplink(t *testing.T) {
	p, err := profile.Load("../../../profile/testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	p.Routes = &profile.Routes{}
	data, err := buildXrayTUNConfigWithIPv6(p, "en8", false)
	if err != nil {
		t.Fatal(err)
	}
	var runtimeConfig struct {
		Inbounds []struct {
			Settings struct {
				Routes []netip.Prefix `json:"autoSystemRoutingTable"`
			}
		}
	}
	if err := json.Unmarshal(data, &runtimeConfig); err != nil {
		t.Fatal(err)
	}
	routes := runtimeConfig.Inbounds[0].Settings.Routes
	if len(routes) == 0 {
		t.Fatal("IPv4-only TUN must still capture IPv4")
	}
	for _, route := range routes {
		if !route.Addr().Is4() {
			t.Fatalf("IPv4-only uplink advertised IPv6 route %v", route)
		}
	}
	internal := bytes.Index(data, []byte(`{"inboundTag":["egg-upstream-dns"],"outboundTag":"warp","type":"field"}`))
	appDNS := bytes.Index(data, []byte(`{"ip":["1.1.1.1","1.0.0.1"],"outboundTag":"egg-ipv4-dns","port":"53","type":"field"}`))
	if internal < 0 || appDNS <= internal || !bytes.Contains(data, []byte(`"queryStrategy":"UseIPv4"`)) {
		t.Fatal("IPv4 DNS needs a separate WARP upstream rule before DNS interception")
	}
}

func TestSplitVLESSCapturesIPv6OverIPv4(t *testing.T) {
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@edge.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	p.Routes = &profile.Routes{Text: "domain:example.org\n203.0.113.0/24\n"}
	peer := netip.MustParseAddr("192.0.2.21")
	for _, native := range []bool{false, true} {
		data, err := buildXrayTUNConfigWithPeer(p, "en8", native, peer)
		if err != nil {
			t.Fatal(err)
		}
		type rule struct {
			IP                   []string
			OutboundTag, RuleTag string
		}
		var cfg struct {
			DNS      struct{ QueryStrategy string }
			Inbounds []struct {
				Settings struct {
					AutoSystemRoutingTable []netip.Prefix
				}
			}
			Routing struct {
				Rules []rule
			}
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		routes := cfg.Inbounds[0].Settings.AutoSystemRoutingTable
		for address, want := range map[string]bool{
			"2606:4700::1111": true, "fd00::1": false, peer.String(): false,
		} {
			if slices.ContainsFunc(routes, func(route netip.Prefix) bool {
				return route.Contains(netip.MustParseAddr(address))
			}) != want {
				t.Errorf("native=%v: incorrect capture of %s", native, address)
			}
		}
		rules := cfg.Routing.Rules
		fallback := slices.IndexFunc(rules, func(rule rule) bool {
			return slices.Equal(rule.IP, []string{"::/0"}) && rule.OutboundTag == "vless"
		})
		if native && fallback != -1 || !native && (fallback < 1 || fallback != len(rules)-2 ||
			rules[fallback-1].RuleTag != "egg-warp-ip" || rules[fallback+1].OutboundTag != "lan-direct") {
			t.Errorf("native=%v: invalid IPv6 fallback rule index %d", native, fallback)
		}
		if cfg.DNS.QueryStrategy == "UseIPv4" {
			t.Errorf("native=%v: AAAA excluded despite an IPv6 path", native)
		}
	}
}

func TestScopedIPv6DefaultRequiresPhysicalGateway(t *testing.T) {
	for _, tc := range []struct {
		output string
		want   bool
	}{
		{"gateway: fe80::1%en0\ninterface: en0\nflags: <UP,GATEWAY,DONE,STATIC>", true},
		{"gateway: fe80::1%utun9\ninterface: utun9", false},
		{"interface: en0", false},
		{"gateway: fe80::1%en0\ninterface: en0\nflags: <UP,REJECT>", false},
		{"gateway: ::\ninterface: en0", false},
	} {
		if got := hasScopedIPv6Default(tc.output, "en0"); got != tc.want {
			t.Errorf("default route %q: got %v, want %v", tc.output, got, tc.want)
		}
	}
}
