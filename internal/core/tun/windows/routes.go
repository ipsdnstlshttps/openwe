package windows

import (
	"errors"
	"fmt"
	"net/netip"
)

var publicTargets = []netip.Addr{
	netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("208.67.222.222"),
	netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("2001:4860:4860::8888"),
}

type interfaceIndices struct{ ipv4, ipv6 uint32 }

func verifyRouteOwnership(peer netip.Addr, uplink uint32, tun interfaceIndices, lookup func(netip.Addr) (uint32, error)) error {
	if !peer.IsValid() || uplink == 0 || tun.ipv4 == 0 || uplink == tun.ipv4 || uplink == tun.ipv6 {
		return errors.New("физический выход и интерфейс Openwe не подтверждены")
	}
	index, err := lookup(peer)
	if err != nil || index != uplink {
		return errors.New("изменился физический маршрут транспортного сервера")
	}
	resolverIndex, err := lookup(netip.MustParseAddr(resolverAddress))
	if err != nil || resolverIndex != tun.ipv4 {
		return errors.New("маршрут к DNS не проходит через Wintun")
	}
	for _, target := range publicTargets {
		if target == peer {
			continue
		}
		want, family := tun.ipv4, "IPv4"
		if target.Is6() {
			want, family = tun.ipv6, "IPv6"
		}
		if want == 0 {
			continue
		}
		index, err := lookup(target)
		if err != nil || index != want {
			return fmt.Errorf("маршрут %s к %s не проходит через Wintun", family, target)
		}
	}
	return nil
}
