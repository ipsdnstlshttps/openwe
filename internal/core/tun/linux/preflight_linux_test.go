package linux

import "testing"

func TestUsesResolvedStubRejectsResolverFallback(t *testing.T) {
	for _, tc := range []struct {
		file  string
		valid bool
	}{
		{"# stub resolver\nnameserver 127.0.0.53\noptions edns0 trust-ad\n", true},
		{"nameserver 127.0.0.54 # systemd-resolved proxy\n", true},
		{"nameserver 127.0.0.53\nnameserver 192.168.1.1\n", false},
		{"nameserver 127.0.0.1\n", false},
		{"# nameserver 127.0.0.53\n", false},
	} {
		if got := usesResolvedStub(tc.file); got != tc.valid {
			t.Errorf("usesResolvedStub(%q) = %v, want %v", tc.file, got, tc.valid)
		}
	}
}
