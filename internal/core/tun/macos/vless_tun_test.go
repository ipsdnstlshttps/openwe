//go:build darwin

package macos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openwe/internal/profile"
)

func TestVLESSRuntimeConfigPinsPeerAndPreservesRouting(t *testing.T) {
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@original.example:443?type=ws&security=tls&sni=front.example&host=host.example&path=%2Ftest")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	p.Routes = &profile.Routes{Text: "domain:tunnel.example\n192.0.2.5\n"}
	peer := netip.MustParseAddr("2001:db8::55")
	data, err := buildXrayTUNConfigWithPeer(p, "en0", true, peer)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"address":"2001:db8::55"`, `"serverName":"front.example"`, `"host":"host.example"`, `"outboundTag":"vless"`, `"tag":"lan-direct"`, `domain:tunnel.example`} {
		if !strings.Contains(string(data), part) {
			t.Fatalf("missing %s", part)
		}
	}
	var cfg struct {
		Inbounds []struct {
			Settings struct{ AutoSystemRoutingTable []netip.Prefix }
		}
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, r := range cfg.Inbounds[0].Settings.AutoSystemRoutingTable {
		if r.Contains(peer) {
			t.Fatal("VLESS endpoint routed through its own tunnel")
		}
	}
	executable := os.Getenv("OPENWE_TEST_XRAY")
	if executable == "" {
		return
	}
	cmd := exec.Command(executable, "run", "-test", "-c", "stdin:")
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Xray rejected generated TUN configuration: %v\n%s", err, out)
	}
}

func TestVLESSTransportResolutionAcrossNetworkChanges(t *testing.T) {
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@original.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	initial := netip.MustParseAddr("192.0.2.2")
	changed := netip.MustParseAddr("192.0.2.3")
	ipv6 := netip.MustParseAddr("2001:db8::2")
	for _, tc := range []struct {
		name  string
		addrs []netip.Addr
		route map[netip.Addr]string
		want  netip.Addr
		err   error
	}{
		{
			name:  "reachable A record preferred",
			addrs: []netip.Addr{ipv6, initial},
			route: map[netip.Addr]string{initial: "en0", ipv6: "en0"},
			want:  initial,
		},
		{
			name:  "changed A record is read on the next session",
			addrs: []netip.Addr{ipv6, changed},
			route: map[netip.Addr]string{changed: "en0", ipv6: "en0"},
			want:  changed,
		},
		{
			name:  "route to IPv6 where IPv4 is unavailable",
			addrs: []netip.Addr{changed, ipv6},
			route: map[netip.Addr]string{ipv6: "en1"},
			want:  ipv6,
		},
		{
			name:  "foreign tunnel is respected",
			addrs: []netip.Addr{changed, ipv6},
			route: map[netip.Addr]string{changed: "utun8", ipv6: "en0"},
			err:   errForeignTUN,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolve := func(_ context.Context, network, host string) ([]netip.Addr, error) {
				if network != "ip" || host != p.VLESS.Address {
					t.Fatalf("unexpected lookup: %s %s", network, host)
				}
				return tc.addrs, nil
			}
			route := func(_ context.Context, ip string) (string, error) {
				return tc.route[netip.MustParseAddr(ip)], nil
			}
			got, err := resolveTransport(t.Context(), p, route, resolve)
			if !errors.Is(err, tc.err) || got.addr != tc.want || got.iface != tc.route[tc.want] {
				t.Fatalf("resolveTransport = %+v, %v; want %s, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestXrayAcceptsDefaultAIRoutes(t *testing.T) {
	executable := os.Getenv("OPENWE_TEST_XRAY")
	if executable == "" {
		t.Skip("set OPENWE_TEST_XRAY to verify the generated routing configuration")
	}
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@edge.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	p.Routes, err = profile.LoadRoutes(filepath.Join(t.TempDir(), "routes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := buildXrayTUNConfigWithPeer(p, "en0", true, netip.MustParseAddr("192.0.2.5"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "run", "-test", "-c", "stdin:")
	cmd.Stdin = bytes.NewReader(data)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Xray rejected expanded default routes: %v\n%s", err, output)
	}
}

func TestLoginRetriesUntilPhysicalVLESSRouteIsReady(t *testing.T) {
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@boot.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	p := nodes[0].Entry.Profile
	ip := netip.MustParseAddr("192.0.2.45")
	attempts := 0
	resolve := func(context.Context, string, string) ([]netip.Addr, error) { return []netip.Addr{ip}, nil }
	lookup := func(_ context.Context, address string) (string, error) {
		if address == "1.1.1.1" || attempts >= 5 {
			return "en0", nil
		}
		return "", errors.New("route not in table")
	}
	connected := false
	retryTunnelStart(t.Context(), time.Millisecond, func(ctx context.Context) error {
		attempts++
		if _, err := lookup(ctx, "1.1.1.1"); err != nil {
			t.Fatal("fixture must have a route for the general probe throughout")
		}
		transport, err := resolveTransport(ctx, p, lookup, resolve)
		if err != nil {
			if !errors.Is(err, errTransportNotReady) {
				t.Fatalf("missing endpoint route is not retriable: %v", err)
			}
			return err
		}
		connected = transport.addr == ip && transport.iface == "en0"
		return nil
	})
	if !connected || attempts != 5 {
		t.Fatalf("transport did not recover: connected=%t, attempts=%d", connected, attempts)
	}
}

func TestLoginUplinkRetryCancelsAndIgnoresPermanentFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"foreign VPN", errForeignTUN},
		{"invalid hostname", &net.DNSError{IsNotFound: true}},
		{"temporary DNS", &net.DNSError{IsTemporary: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@boot.example:443?security=tls")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			attempts := 0
			retryTunnelStart(ctx, time.Hour, func(probe context.Context) error {
				attempts++
				route := func(context.Context, string) (string, error) { return "utun9", nil }
				resolve := func(context.Context, string, string) ([]netip.Addr, error) {
					if errors.Is(tc.err, errForeignTUN) {
						return []netip.Addr{netip.MustParseAddr("192.0.2.45")}, nil
					}
					return nil, tc.err
				}
				_, err := resolveTransport(probe, nodes[0].Entry.Profile, route, resolve)
				if errors.Is(err, errTransportNotReady) != (tc.name == "temporary DNS") {
					t.Fatalf("wrong retry classification: %v", err)
				}
				if tc.name == "temporary DNS" {
					cancel()
				}
				return err
			})
			if attempts != 1 {
				t.Fatalf("unexpected number of attempts: %d", attempts)
			}
		})
	}
}
