//go:build darwin

package macos

import "testing"

func TestMacOSVPNStatus(t *testing.T) {
	inactive := "Available network connection services in the current set (*=enabled):\n* (Disconnected) id VPN (example.client) \"(Connected)\"\n"
	for _, tc := range []struct {
		output string
		active bool
	}{
		{inactive, false},
		{inactive + "* (Connected) id VPN (example.client) \"VPN\"\n", true},
		{inactive + "* (Connecting) id VPN (example.client) \"VPN\"\n", true},
	} {
		if got := macOSVPNActive(tc.output); got != tc.active {
			t.Fatalf("macOSVPNActive(%q) = %t, want %t", tc.output, got, tc.active)
		}
	}
}
