package warp

import (
	"bytes"
	"net"
	"testing"
)

type recordingConn struct {
	net.Conn
	writes [][]byte
}

func (c *recordingConn) Write(p []byte) (int, error) {
	c.writes = append(c.writes, bytes.Clone(p))
	return len(p), nil
}

func TestRegistrationTLSSplitsOnlyInitialClientHello(t *testing.T) {
	underlying := &recordingConn{}
	conn := &registrationTLSConn{Conn: underlying}
	hello := []byte{22, 3, 1, 0, 10, 1, 0, 0, 6, 1, 2, 3, 4, 5, 6}
	if n, err := conn.Write(hello); err != nil || n != len(hello) {
		t.Fatalf("write returned %d, %v", n, err)
	}
	if _, err := conn.Write(hello); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		{22, 3, 1, 0, 8, 1, 0, 0, 6, 1, 2, 3, 4},
		{22, 3, 1, 0, 2, 5, 6},
		hello,
	}
	if len(underlying.writes) != len(want) {
		t.Fatalf("got %d writes, want %d", len(underlying.writes), len(want))
	}
	for i := range want {
		if !bytes.Equal(underlying.writes[i], want[i]) {
			t.Fatalf("unexpected record %d", i)
		}
	}
}
