package tun

import "openwe/internal/profile"

// IPv6Policy is used for system route capture, Xray routing, and DNS answers.
type IPv6Policy struct {
	Capture     bool
	Fallback    bool // Unmatched public IPv6 goes through the selected profile.
	DNSIPv4Only bool
}

func PlanIPv6(p profile.Profile, nativeIPv6, available bool) IPv6Policy {
	supportsIPv6 := p.Type == "vless"
	if !supportsIPv6 {
		warp, err := p.XrayWARP()
		supportsIPv6 = err == nil && warp.FullIPv6
	}
	return planIPv6(p.Routes != nil, nativeIPv6, supportsIPv6, available)
}

func planIPv6(split, native, supports, available bool) IPv6Policy {
	fallback := available && split && !native && supports
	return IPv6Policy{
		Capture:     available && (!split || native || supports),
		Fallback:    fallback,
		DNSIPv4Only: !available || !split && !supports || split && !native && !fallback,
	}
}
