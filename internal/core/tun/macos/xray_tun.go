//go:build darwin

package macos

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"openwe/internal/core/tun"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"openwe/internal/profile"
)

const xrayGateway = "198.18.8.1/30"

var xrayLocalAddress = netip.MustParsePrefix(xrayGateway).Addr().Next()

func xrayTUNConfig(p profile.Profile) ([]byte, error) {
	return buildXrayTUNConfig(p, "auto")
}

func buildXrayTUNConfig(p profile.Profile, physicalInterface string) ([]byte, error) {
	return buildXrayTUNConfigWithIPv6(p, physicalInterface, p.Routes != nil && (physicalInterface == "auto" || publicIPv6OnUplink(physicalInterface)))
}

func publicIPv6OnUplink(physicalInterface string) bool {
	iface, err := net.InterfaceByName(physicalInterface)
	if err != nil {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil || !hasPublicIPv6(addrs) {
		return false
	}
	// An address can outlive its router advertisement. Check the scoped
	// physical default, including while the TUN owns public IPv6 prefixes.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", "-inet6", "-ifscope", physicalInterface, "default").Output()
	return err == nil && hasScopedIPv6Default(string(out), physicalInterface)
}

func hasScopedIPv6Default(output, name string) bool {
	var iface, gateway string
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch key {
		case "interface":
			iface = strings.TrimSpace(value)
		case "gateway":
			gateway = strings.TrimSpace(value)
		case "flags":
			if strings.Contains(value, "REJECT") || strings.Contains(value, "BLACKHOLE") {
				return false
			}
		}
	}
	ip, err := netip.ParseAddr(gateway)
	return iface == name && err == nil && ip.Is6() && !ip.IsUnspecified()
}

func hasPublicIPv6(addresses []net.Addr) bool {
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr()
		if ip.Is6() && !ip.Is4In6() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

func buildXrayTUNConfigWithIPv6(p profile.Profile, physicalInterface string, nativeIPv6 bool) ([]byte, error) {
	return buildXrayTUNConfigWithPeer(p, physicalInterface, nativeIPv6, netip.Addr{})
}

func buildXrayTUNConfigWithPeer(p profile.Profile, physicalInterface string, nativeIPv6 bool, peer netip.Addr) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	// Include the physical transport exception in the system routing table.
	if p.Type != "vless" {
		warp, err := p.XrayWARP()
		if err != nil {
			return nil, err
		}
		peer = warp.Remote.Addr()
	}
	name, err := availableXrayTUN()
	if err != nil {
		return nil, err
	}
	routes := xraySystemRoutes(peer)
	if !tun.PlanIPv6(p, nativeIPv6, true).Capture {
		routes = slices.DeleteFunc(routes, func(route string) bool { return strings.Contains(route, ":") })
	}
	return tun.BuildXrayTUNConfig(p, tun.XrayTUNOptions{
		Inbound: map[string]any{
			"name": name, "gateway": []string{xrayGateway}, "mtu": 1280,
			"autoSystemRoutingTable": routes, "autoOutboundsInterface": physicalInterface,
		},
		BindFreedom: physicalInterface, NativeIPv6: nativeIPv6, Peer: peer,
	})
}

func trustedXrayBinary(data []byte) bool {
	sum := sha256.Sum256(data)
	return runtime.GOARCH == "arm64" && hex.EncodeToString(sum[:]) == "53dedf34243b85cd637dd1041de5383373872e6e021105b7e8be876f5f0ea023"
}

// Xray's automatic Darwin range ends at utun1024. macOS already uses
// higher-numbered interfaces on long-running machines.
func availableXrayTUN() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", errors.New("не удалось получить список интерфейсов для Xray TUN")
	}
	used := make(map[string]bool, len(interfaces))
	for _, iface := range interfaces {
		used[iface.Name] = true
	}
	for index := 2048; index < 4096; index++ {
		name := fmt.Sprintf("utun%d", index)
		if !used[name] {
			return name, nil
		}
	}
	return "", errors.New("нет свободного интерфейса для Xray TUN")
}

func findXrayTUNInterface() string {
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if !strings.HasPrefix(iface.Name, "utun") {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil && prefix.Addr() == xrayLocalAddress {
				return iface.Name
			}
		}
	}
	return ""
}

// The sibling prefixes along the path to peer cover the entire IPv4 space
// except that address. No host route needs to be installed or cleaned up.
func ipv4RoutesExcept(peer netip.Addr) []string {
	address := peer.As4()
	routes := make([]string, 0, 32)
	for bit := range 32 {
		sibling := address
		sibling[bit/8] ^= byte(0x80 >> (bit % 8))
		prefix := netip.PrefixFrom(netip.AddrFrom4(sibling), bit+1).Masked()
		routes = append(routes, prefix.String())
	}
	return routes
}

// Leave LAN destinations to Darwin. Also keep both unspecified addresses
// out of utun: Darwin's scoped lookup falls back to the all-zero route key.
// A TUN prefix covering that key can hide the physical default from a
// socket bound to en0, even while the ordinary default still exists.
func xraySystemRoutes(peer netip.Addr) []string {
	routes := []string{"0.0.0.0/1", "128.0.0.0/1", "::/1", "8000::/1"}
	if peer.Is4() {
		routes = append(ipv4RoutesExcept(peer), "::/1", "8000::/1")
	}
	exclusions := append([]string{"0.0.0.0/8", "::/16"}, tun.LocalIPv4...)
	exclusions = append(exclusions, tun.LocalIPv6...)
	if peer.Is6() {
		exclusions = append(exclusions, netip.PrefixFrom(peer, 128).String())
	}
	return tun.ExcludeRoutes(routes, exclusions)
}

type transportEndpoint struct {
	addr  netip.Addr
	iface string
}

func xrayPhysicalInterface(ctx context.Context, p profile.Profile, lookup routeLookup) (string, error) {
	transport, err := resolveTransport(ctx, p, lookup, net.DefaultResolver.LookupNetIP)
	return transport.iface, err
}

var errTransportNotReady = errors.New("физическая сеть ещё не готова")

type endpointLookup func(context.Context, string, string) ([]netip.Addr, error)

func resolveTransport(ctx context.Context, p profile.Profile, lookup routeLookup, resolve endpointLookup) (transportEndpoint, error) {
	if p.Type != "vless" {
		warp, err := p.XrayWARP()
		if err != nil {
			return transportEndpoint{}, err
		}
		return transportForAddress(ctx, warp.Remote.Addr(), lookup)
	}
	if err := p.Validate(); err != nil {
		return transportEndpoint{}, err
	}
	ip, err := netip.ParseAddr(p.VLESS.Address)
	candidates := []netip.Addr{ip}
	if err != nil {
		candidates, err = resolve(ctx, "ip", p.VLESS.Address)
		if err != nil {
			var dnsErr *net.DNSError
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
				return transportEndpoint{}, errors.New("имя сервера VLESS не найдено")
			}
			return transportEndpoint{}, fmt.Errorf("не удалось разрешить имя сервера VLESS до запуска TUN: %w", errTransportNotReady)
		}
	}
	// Keep the same IPv4 preference as the existing macOS uplink guard.
	hasCandidate := false
	for _, ipv4 := range []bool{true, false} {
		for _, ip := range candidates {
			ip = ip.Unmap()
			if !ip.IsValid() || ip.Is4() != ipv4 ||
				ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
				slices.Contains(tun.TunnelDNS, ip.String()) {
				continue
			}
			hasCandidate = true
			result, err := transportForAddress(ctx, ip, lookup)
			if err == nil || errors.Is(err, errForeignTUN) {
				return result, err
			}
		}
	}
	if !hasCandidate {
		return transportEndpoint{}, errors.New("у сервера VLESS нет допустимого IP-адреса")
	}
	return transportEndpoint{}, fmt.Errorf("не подтверждён физический маршрут к серверу VLESS: %w", errTransportNotReady)
}

func transportForAddress(ctx context.Context, address netip.Addr, lookup routeLookup) (transportEndpoint, error) {
	iface, err := lookup(ctx, address.String())
	if err == nil && strings.HasPrefix(iface, "utun") {
		return transportEndpoint{}, fmt.Errorf("%w: маршрут к серверу использует %s", errForeignTUN, iface)
	}
	number, physical := strings.CutPrefix(iface, "en")
	_, indexErr := strconv.ParseUint(number, 10, 32)
	if err != nil || !physical || indexErr != nil {
		return transportEndpoint{}, fmt.Errorf("не подтверждён физический маршрут к серверу: %w", errTransportNotReady)
	}
	return transportEndpoint{addr: address, iface: iface}, nil
}
