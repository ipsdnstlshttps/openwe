package windows

import (
	"errors"
	"net/netip"
	"testing"
)

func TestRouteOwnershipRejectsBypassesAndTransportLoop(t *testing.T) {
	peer := netip.MustParseAddr("192.0.2.1")
	tun := interfaceIndices{ipv4: 37, ipv6: 38}
	const uplink = 42
	lookup := func(address netip.Addr) (uint32, error) {
		switch {
		case address == peer:
			return uplink, nil
		case address.Is6():
			return tun.ipv6, nil
		default:
			return tun.ipv4, nil
		}
	}
	if err := verifyRouteOwnership(peer, uplink, tun, lookup); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{peer.String(), "8.8.8.8", "208.67.222.222", resolverAddress, "2606:4700:4700::1111"} {
		broken := netip.MustParseAddr(addr)
		err := verifyRouteOwnership(peer, uplink, tun, func(address netip.Addr) (uint32, error) {
			if address == broken {
				return 99, nil
			}
			return lookup(address)
		})
		if err == nil {
			t.Errorf("missed incorrect routing for %s", broken)
		}
	}
	if err := verifyRouteOwnership(peer, uplink, interfaceIndices{ipv4: tun.ipv4}, func(address netip.Addr) (uint32, error) {
		if address.Is6() {
			return 0, errors.New("no IPv6 routing")
		}
		return lookup(address)
	}); err != nil {
		t.Fatal(err)
	}
}
