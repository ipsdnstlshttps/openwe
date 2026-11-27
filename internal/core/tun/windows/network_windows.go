package windows

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// bestInterface reads the OS routing decision without sending a packet.
func bestInterface(ip netip.Addr) (uint32, error) {
	var socket win.Sockaddr
	switch {
	case ip.Is4():
		socket = &win.SockaddrInet4{Addr: ip.As4()}
	case ip.Is6() && ip.Zone() == "":
		socket = &win.SockaddrInet6{Addr: ip.As16()}
	default:
		return 0, errors.New("неподдерживаемый адрес для проверки маршрута Windows")
	}
	var index uint32
	err := win.GetBestInterfaceEx(socket, &index)
	return index, err
}

func verifyTUNNetwork(peer netip.Addr, uplink uint32, captureIPv6 bool) error {
	indices, err := readTUNAdapter(captureIPv6)
	if err != nil {
		return err
	}
	return verifyRouteOwnership(peer, uplink, indices, bestInterface)
}

func verifyNetworkReleased() error {
	interfaces, err := net.Interfaces()
	if err != nil {
		return errors.New("не удалось проверить освобождение Wintun")
	}
	for _, iface := range interfaces {
		if iface.Name != adapterName {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			return errors.New("не удалось проверить адреса Wintun после отключения")
		}
		for _, value := range addresses {
			prefix, err := netip.ParsePrefix(value.String())
			if err == nil && (prefix.Addr() == netip.MustParsePrefix(addressIPv4).Addr() || prefix.Addr() == netip.MustParsePrefix(addressIPv6).Addr()) {
				return errors.New("после остановки Xray на Wintun сохранился адрес Openwe")
			}
		}
		for _, target := range publicTargets {
			if index, err := bestInterface(target); err == nil && index == uint32(iface.Index) {
				return errors.New("после остановки Xray системный маршрут остался на Wintun")
			}
		}
	}
	return nil
}

func readTUNAdapter(captureIPv6 bool) (interfaceIndices, error) {
	adapter, err := findAdapter(func(candidate *win.IpAdapterAddresses) bool {
		return win.UTF16PtrToString(candidate.FriendlyName) == adapterName
	})
	if err != nil {
		return interfaceIndices{}, err
	}
	if adapter == nil {
		return interfaceIndices{}, errors.New("интерфейс Wintun Openwe отсутствует")
	}
	return checkTUNAdapter(adapter, captureIPv6)
}

func findAdapter(matches func(*win.IpAdapterAddresses) bool) (*win.IpAdapterAddresses, error) {
	const flags = win.GAA_FLAG_SKIP_ANYCAST | win.GAA_FLAG_SKIP_MULTICAST
	var size uint32 = 15 * 1024
	for range 3 {
		buffer := make([]byte, size)
		first := (*win.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := win.GetAdaptersAddresses(win.AF_UNSPEC, flags, 0, first, &size)
		if err == win.ERROR_BUFFER_OVERFLOW && size > 0 {
			continue
		}
		if err != nil {
			return nil, errors.New("не удалось получить список интерфейсов Windows")
		}
		for adapter := first; adapter != nil; adapter = adapter.Next {
			if matches(adapter) {
				return adapter, nil
			}
		}
		return nil, nil
	}
	return nil, errors.New("список интерфейсов Windows изменился во время проверки")
}

func publicIPv6OnUplink(index uint32) bool {
	v6Index, err := bestInterface(publicTargets[2])
	if err != nil || v6Index == 0 {
		return false
	}
	adapter, err := findAdapter(func(candidate *win.IpAdapterAddresses) bool {
		return candidate.Ipv6IfIndex == v6Index && (candidate.IfIndex == index || candidate.Ipv6IfIndex == index)
	})
	return err == nil && hasPublicIPv6(adapter)
}

func hasPublicIPv6(adapter *win.IpAdapterAddresses) bool {
	if adapter == nil || adapter.OperStatus != win.IfOperStatusUp {
		return false
	}
	for entry := adapter.FirstUnicastAddress; entry != nil; entry = entry.Next {
		if entry.DadState != win.IpDadStatePreferred {
			continue
		}
		ip, ok := netip.AddrFromSlice(entry.Address.IP())
		if ok && ip.Is6() && !ip.Is4In6() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

func checkTUNAdapter(adapter *win.IpAdapterAddresses, captureIPv6 bool) (interfaceIndices, error) {
	var indices interfaceIndices
	if adapter.OperStatus != win.IfOperStatusUp {
		return indices, errors.New("интерфейс Wintun Openwe ещё не готов")
	}
	ipv4 := netip.MustParsePrefix(addressIPv4).Addr()
	ipv6 := netip.MustParsePrefix(addressIPv6).Addr()
	for entry := adapter.FirstUnicastAddress; entry != nil; entry = entry.Next {
		if entry.DadState != win.IpDadStatePreferred {
			continue
		}
		ip, ok := netip.AddrFromSlice(entry.Address.IP())
		if !ok {
			continue
		}
		switch ip.Unmap() {
		case ipv4:
			indices.ipv4 = adapter.IfIndex
		case ipv6:
			if captureIPv6 {
				indices.ipv6 = adapter.Ipv6IfIndex
			}
		}
	}
	if indices.ipv4 == 0 || captureIPv6 && indices.ipv6 == 0 {
		return indices, errors.New("адреса интерфейса Wintun Openwe ещё не готовы")
	}
	if !slices.Equal(adapterDNS(adapter), []string{resolverAddress}) {
		return indices, errors.New("DNS интерфейса Wintun Openwe не подтверждён")
	}
	return indices, nil
}

func adapterDNS(adapter *win.IpAdapterAddresses) []string {
	var dns []string
	for entry := adapter.FirstDnsServerAddress; entry != nil; entry = entry.Next {
		if ip, ok := netip.AddrFromSlice(entry.Address.IP()); ok {
			dns = append(dns, ip.Unmap().String())
		}
	}
	return dns
}
