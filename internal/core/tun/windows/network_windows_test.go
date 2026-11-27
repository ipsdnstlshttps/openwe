package windows

import (
	"net"
	"net/netip"
	"testing"
)

func TestBestInterfaceResolvesWindowsLoopback(t *testing.T) {
	index, err := bestInterface(netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	iface, err := net.InterfaceByIndex(int(index))
	if err != nil || iface.Flags&net.FlagLoopback == 0 {
		t.Fatalf("Windows route to loopback returned interface %d, error %v", index, err)
	}
}
