// Package windows owns Openwe's Windows TUN integration.
package windows

import (
	"errors"
	"net/netip"
	"openwe/internal/core/tun"
	"slices"

	"openwe/internal/profile"
)

const (
	adapterName     = "Openwe TUN"
	resolverAddress = "198.18.8.1"
	addressIPv4     = "198.18.8.2/30"
	addressIPv6     = "fd66:6574:6871::2/64"
)

// buildTUNConfig receives the transport address resolved on the existing
// network, before Wintun is active. For WARP it is recorded in the profile.
// The outbound interface is the Windows-selected route to that same peer.
func buildTUNConfig(p profile.Profile, peer netip.Addr, nativeIPv6 bool, outboundInterface string) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if p.Type == "vless" {
		if !peer.IsValid() {
			peer, _ = netip.ParseAddr(p.VLESS.Address)
		}
	} else {
		warp, err := p.XrayWARP()
		if err != nil {
			return nil, err
		}
		peer = warp.Remote.Addr()
	}
	peer = peer.Unmap()
	if !peer.IsGlobalUnicast() || peer.Zone() != "" || (peer.Is6() && !nativeIPv6) {
		return nil, errors.New("транспортному серверу нужен доступный IP-адрес физической сети")
	}
	if slices.Contains(tun.TunnelDNS, peer.String()) || peer.String() == resolverAddress {
		return nil, errors.New("адрес транспортного сервера совпадает с DNS туннеля")
	}
	if netip.MustParsePrefix(addressIPv4).Contains(peer) || netip.MustParsePrefix(addressIPv6).Contains(peer) {
		return nil, errors.New("адрес транспортного сервера попадает в сеть интерфейса Openwe")
	}

	captureIPv6 := tun.PlanIPv6(p, nativeIPv6, true).Capture
	gateways := []string{addressIPv4}
	if captureIPv6 {
		gateways = append(gateways, addressIPv6)
	}

	// Let Xray manage the Wintun routes and its own egress binding. Only
	// block an uncaptured IPv6 path to the public internet, preserving LAN.
	return tun.BuildXrayTUNConfig(p, tun.XrayTUNOptions{
		Inbound: map[string]any{
			"name":                   adapterName,
			"mtu":                    1280,
			"gateway":                gateways,
			"dns":                    []string{resolverAddress},
			"autoSystemRoutingTable": tun.PublicTUNRoutes(peer, captureIPv6),
			"autoOutboundsInterface": outboundInterface,
			"autoSystemWfpBlockLeak": []string{"dns", "[2000::/3]:misconfigtun"},
		},
		NativeIPv6: nativeIPv6, Peer: peer,
		SystemDNS: netip.MustParseAddr(resolverAddress),
		// A numeric DoH endpoint needs no system DNS to bootstrap.
		DNSUpstreams: []string{"https://1.1.1.1/dns-query", "https://1.0.0.1/dns-query"},
	})
}
