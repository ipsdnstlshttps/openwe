package tun

import "net/netip"

// PublicTUNRoutes captures public traffic while leaving local ranges and the
// transport peer on their existing routes. Platforms may exclude their own
// connected subnets before the core adds routes to the OS.
func PublicTUNRoutes(peer netip.Addr, captureIPv6 bool, extra ...string) []string {
	routes := []string{"0.0.0.0/1", "128.0.0.0/1"}
	if captureIPv6 {
		routes = append(routes, "::/1", "8000::/1")
	}
	exclusions := []string{
		"0.0.0.0/8", "127.0.0.0/8", "224.0.0.0/4", "255.255.255.255/32",
		"::/16", "ff00::/8",
	}
	if peer.IsValid() {
		exclusions = append(exclusions, netip.PrefixFrom(peer, peer.BitLen()).String())
	}
	exclusions = append(exclusions, LocalIPv4...)
	exclusions = append(exclusions, LocalIPv6...)
	return ExcludeRoutes(routes, append(exclusions, extra...))
}

// ExcludeRoutes subtracts CIDR ranges without relying on the OS to prefer a
// physical route for the excluded addresses. All inputs are internal CIDRs.
func ExcludeRoutes(routes, exclusions []string) []string {
	for _, cidr := range exclusions {
		excluded := netip.MustParsePrefix(cidr).Masked()
		var remaining []string
		for _, route := range routes {
			prefix := netip.MustParsePrefix(route).Masked()
			switch {
			case !prefix.Overlaps(excluded):
				remaining = append(remaining, route)
			case prefix.Bits() < excluded.Bits():
				for bit := prefix.Bits(); bit < excluded.Bits(); bit++ {
					address := excluded.Addr().AsSlice()
					address[bit/8] ^= byte(0x80 >> (bit % 8))
					sibling, _ := netip.AddrFromSlice(address)
					remaining = append(remaining, netip.PrefixFrom(sibling, bit+1).Masked().String())
				}
			}
		}
		routes = remaining
	}
	return routes
}
