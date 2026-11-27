package linux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"

	"openwe/internal/core/xray"
	"openwe/internal/profile"
)

const xrayVersion = "26.11.9"

var (
	errForeignVPN     = errors.New("обнаружен другой активный VPN")
	errUplinkNotReady = errors.New("физическая сеть ещё не готова")
)

// CheckTUN validates the host prerequisites and generated config without
// opening the device, making route changes, or starting the resolver takeover.
func CheckTUN(ctx context.Context, p profile.Profile, binary string) error {
	_, _, err := prepareTUN(ctx, p, binary)
	return err
}

func prepareTUN(ctx context.Context, p profile.Profile, binary string) ([]byte, uplink, error) {
	if err := p.Validate(); err != nil {
		return nil, uplink{}, err
	}
	device, err := os.Stat("/dev/net/tun")
	if err != nil || device.Mode()&os.ModeCharDevice == 0 {
		return nil, uplink{}, errors.New("устройство /dev/net/tun недоступно")
	}
	if _, err := net.InterfaceByName(interfaceName); err == nil {
		return nil, uplink{}, errNetworkHeld
	}
	ip, err := exec.LookPath("ip")
	if err != nil {
		return nil, uplink{}, errors.New("для проверки маршрутов нужен ip из iproute2")
	}
	if err := CheckSystemDNS(ctx); err != nil {
		return nil, uplink{}, err
	}
	link, err := resolveUplink(ctx, p, ip)
	if err != nil {
		return nil, uplink{}, err
	}
	config, err := buildTUNConfig(p, link)
	if err != nil {
		return nil, uplink{}, err
	}
	info, err := xray.Probe(ctx, binary)
	if err != nil || info.Version != xrayVersion {
		return nil, uplink{}, errors.New("системному TUN для Linux нужен Xray " + xrayVersion)
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(check, binary, "run", "-test", "-c", "stdin:")
	command.Stdin = bytes.NewReader(config)
	command.Dir = "/"
	if err := command.Run(); err != nil {
		return nil, uplink{}, errors.New("Xray отклонил конфигурацию Linux TUN")
	}
	return config, link, nil
}

// CheckSystemDNS checks resolver configuration without modifying it.
func CheckSystemDNS(ctx context.Context) error {
	resolver, err := exec.LookPath("resolvectl")
	if err != nil {
		return errors.New("для системного DNS нужен systemd-resolved с resolvectl")
	}
	dns, cancelDNS := context.WithTimeout(ctx, 2*time.Second)
	err = exec.CommandContext(dns, resolver, "status").Run()
	cancelDNS()
	if err != nil {
		return errors.Join(errors.New("systemd-resolved не ответил. Проверьте systemctl status systemd-resolved"), errUplinkNotReady)
	}
	file, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return errors.New("не удалось прочитать /etc/resolv.conf")
	}
	if !usesResolvedStub(string(file)) {
		return errors.New("systemd-resolved работает, но /etc/resolv.conf его обходит. Проверьте ls -l /etc/resolv.conf и настройки DNS сетевого менеджера")
	}
	return nil
}

func usesResolvedStub(file string) bool {
	count := 0
	for _, line := range strings.Split(file, "\n") {
		line, _, _ = strings.Cut(line, "#")
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "nameserver" {
			continue
		}
		if len(fields) != 2 || (fields[1] != "127.0.0.53" && fields[1] != "127.0.0.54") {
			return false
		}
		count++
	}
	return count > 0
}

func resolveUplink(ctx context.Context, p profile.Profile, ip string) (uplink, error) {
	var candidates []netip.Addr
	if p.Type == "xray-warp" {
		warp, err := p.XrayWARP()
		if err != nil {
			return uplink{}, err
		}
		candidates = []netip.Addr{warp.Remote.Addr()}
	} else if addr, err := netip.ParseAddr(p.VLESS.Address); err == nil {
		candidates = []netip.Addr{addr}
	} else {
		look, cancel := context.WithTimeout(ctx, 4*time.Second)
		var err error
		candidates, err = net.DefaultResolver.LookupNetIP(look, "ip", p.VLESS.Address)
		cancel()
		if err != nil {
			var dnsErr *net.DNSError
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
				return uplink{}, errors.New("имя сервера VLESS не найдено")
			}
			return uplink{}, errors.Join(errors.New("DNS не разрешил адрес сервера VLESS"), errUplinkNotReady)
		}
	}

	// Detect a foreign VPN even when the transport endpoint has a host route.
	_, ipv6Name, err := publicUplinks(ctx, ip)
	if err != nil {
		return uplink{}, err
	}
	for _, ipv6 := range []bool{false, true} {
		for _, addr := range candidates {
			peer := addr.Unmap()
			if !peer.IsGlobalUnicast() || peer.Zone() != "" || peer.Is6() != ipv6 {
				continue
			}
			name, err := routeInterface(ctx, ip, peer)
			if err != nil {
				continue
			}
			if err := checkUplinkKind(ctx, ip, name); err != nil {
				return uplink{}, err
			}
			setting, _ := os.ReadFile("/proc/sys/net/ipv6/conf/default/disable_ipv6")
			capture := strings.TrimSpace(string(setting)) == "0"
			if !capture && (ipv6 || ipv6Name != "") {
				return uplink{}, errors.New("ядро не разрешает захват доступного IPv6 новым интерфейсом")
			}
			return uplink{name: name, peer: peer, ipv6: capture, nativeIPv6: ipv6 || name == ipv6Name}, nil
		}
	}
	return uplink{}, errors.Join(errors.New("физический маршрут до сервера Xray недоступен"), errUplinkNotReady)
}

var publicTargets = []netip.Addr{
	netip.MustParseAddr("8.8.8.8"),
	netip.MustParseAddr("208.67.222.222"),
	netip.MustParseAddr("2606:4700:4700::1111"),
}

func publicUplinks(ctx context.Context, ip string) (ipv4, ipv6 string, err error) {
	for _, target := range publicTargets {
		name, err := routeInterface(ctx, ip, target)
		if err != nil || name == interfaceName {
			continue
		}
		if err := checkUplinkKind(ctx, ip, name); err != nil {
			return "", "", err
		}
		if target.Is6() {
			ipv6 = name
		} else {
			ipv4 = name
		}
	}
	return ipv4, ipv6, nil
}

// CheckLoginNetwork gives the physical network time to initialize after login.
func CheckLoginNetwork(ctx context.Context) (bool, error) {
	ip, err := exec.LookPath("ip")
	if err != nil {
		return false, errors.New("для проверки маршрутов нужен ip из iproute2")
	}
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	err = waitForUplink(wait, time.Second, time.Time{}, false, func(ctx context.Context) error {
		ipv4, ipv6, err := publicUplinks(ctx, ip)
		if err != nil {
			return err
		}
		if ipv4 == "" && ipv6 == "" {
			return errUplinkNotReady
		}
		return nil
	})
	if errors.Is(err, errForeignVPN) {
		return true, nil
	}
	return false, err
}

func routeInterface(ctx context.Context, ip string, target netip.Addr) (string, error) {
	query, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	family := "-4"
	if target.Is6() {
		family = "-6"
	}
	output, err := exec.CommandContext(query, ip, family, "-j", "route", "get", target.String()).Output()
	var result []struct{ Dev string }
	if err != nil || json.Unmarshal(output, &result) != nil || len(result) != 1 || result[0].Dev == "" {
		return "", errors.New("не удалось определить системный маршрут")
	}
	return result[0].Dev, nil
}

func checkUplinkKind(ctx context.Context, ip, name string) error {
	query, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(query, ip, "-j", "-d", "link", "show", "dev", name).Output()
	var result []struct {
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if err != nil || json.Unmarshal(output, &result) != nil || len(result) != 1 {
		return errors.Join(errors.New("не удалось проверить интерфейс физической сети"), errUplinkNotReady)
	}
	switch result[0].LinkInfo.Kind {
	case "tun", "wireguard", "xfrm", "ovpn":
		return errForeignVPN
	}
	if name == "lo" || name == interfaceName {
		return errUplinkNotReady
	}
	return nil
}
