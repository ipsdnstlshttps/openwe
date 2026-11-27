// Package linux holds the Linux-specific integration with Xray TUN.
package linux

import (
	"errors"
	"net/netip"
	"openwe/internal/core/tun"
	"slices"

	"openwe/internal/profile"
)

const (
	interfaceName = "openwe0"
	addressIPv4   = "198.18.8.1/30"
	addressIPv6   = "fd66:6574:6871::1/64"
)

type uplink struct {
	name       string
	peer       netip.Addr
	ipv6       bool
	nativeIPv6 bool
}

func buildTUNConfig(p profile.Profile, link uplink) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if p.Type == "xray-warp" {
		warp, err := p.XrayWARP()
		if err != nil {
			return nil, err
		}
		link.peer = warp.Remote.Addr()
	}
	peer := link.peer.Unmap()
	if link.nativeIPv6 && !link.ipv6 {
		return nil, errors.New("физический IPv6 доступен, но ядро не разрешает IPv6 для нового TUN")
	}
	if link.name == "" || link.name == interfaceName || !peer.IsGlobalUnicast() || peer.Zone() != "" || peer.Is6() && !link.nativeIPv6 {
		return nil, errors.New("нужен физический маршрут до сервера Xray")
	}
	if slices.Contains(tun.TunnelDNS, peer.String()) || netip.MustParsePrefix(addressIPv4).Contains(peer) || netip.MustParsePrefix(addressIPv6).Contains(peer) {
		return nil, errors.New("адрес сервера Xray совпадает с адресом сети туннеля или DNS")
	}
	captureIPv6 := tun.PlanIPv6(p, link.nativeIPv6, link.ipv6).Capture
	gateways := []string{addressIPv4}
	if captureIPv6 {
		gateways = append(gateways, addressIPv6)
	}
	return tun.BuildXrayTUNConfig(p, tun.XrayTUNOptions{
		Inbound: map[string]any{
			"name":                   interfaceName,
			"mtu":                    1280,
			"gateway":                gateways,
			"autoSystemRoutingTable": tun.PublicTUNRoutes(peer, captureIPv6, addressIPv4),
			"autoOutboundsInterface": link.name,
			"autoSystemDnsToGateway": true,
		},
		Peer:          peer,
		NativeIPv6:    link.nativeIPv6,
		DisableIPv6:   !link.ipv6,
		UserspaceWARP: true,
		SystemDNS:     netip.MustParsePrefix(addressIPv4).Addr().Next(),
	})
}
