//go:build darwin

package macos

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"openwe/internal/core"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHelperRequestBoundary(t *testing.T) {
	for _, data := range []string{
		`{"version":2,"operation":"exec"}`,
		`{"version":3,"operation":"ping"}`,
		`{"version":2,"operation":"connect"}`,
		`{"version":2,"operation":"ping","config":"/tmp/arbitrary"}`,
		`{"version":2,"operation":"release","profile":{}}`,
		`{"version":2,"operation":"connect","profile":{"type":"direct"}}`,
	} {
		var frame bytes.Buffer
		binary.Write(&frame, binary.BigEndian, uint32(len(data)))
		frame.WriteString(data)
		if _, err := readHelperRequest(&frame); err == nil {
			t.Fatalf("accepted invalid request: %s", data)
		}
	}
	var huge bytes.Buffer
	binary.Write(&huge, binary.BigEndian, uint32(65537))
	if _, err := readHelperRequest(&huge); err == nil {
		t.Fatal("unbounded frame accepted")
	}
}
func TestHelperFramePreservesStop(t *testing.T) {
	var frame bytes.Buffer
	if err := writeHelperRequest(&frame, helperRequest{Operation: "ping"}); err != nil {
		t.Fatal(err)
	}
	frame.WriteString("stop\n")
	req, err := readHelperRequest(&frame)
	if err != nil || req.Operation != "ping" {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(&frame)
	if string(rest) != "stop\n" {
		t.Fatal("control bytes consumed by handshake")
	}
}
func TestHelperPeerCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if e == nil {
			defer c.Close()
			uid, e2 := peerUID(c)
			e = e2
			if e == nil && uid != uint32(os.Getuid()) {
				e = io.ErrUnexpectedEOF
			}
		}
		done <- e
	}()
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || uid != uint32(os.Getuid()) {
		t.Fatalf("wrong peer credentials %d %v", uid, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestSessionCleanMarkerSplit(t *testing.T) {
	d := &diagnostics{}
	for _, b := range []byte("egg-worker: session-clean\n") {
		d.Write([]byte{b})
	}
	if !d.CleanExit() {
		t.Fatal("clean shutdown not recognized across stream boundaries")
	}
}

func TestHelperAutoUpdateRequiresIdleSession(t *testing.T) {
	if !helperIdleForUpdate(core.Snapshot{State: "disconnected"}) {
		t.Fatal("idle helper should be eligible for update")
	}
	if !helperIdleForUpdate(core.Snapshot{State: "error", Error: "HTTPS timeout"}) {
		t.Fatal("failed session with no resources should be eligible for update")
	}
	for _, snapshot := range []core.Snapshot{
		{State: "connected"},
		{State: "starting"},
		{State: "stopping"},
		{State: "recovering"},
		{State: "error", KillSwitchActive: true},
		{State: "error", Endpoint: "utun1"},
		{State: "disconnected", KillSwitchActive: true},
		{},
	} {
		if helperIdleForUpdate(snapshot) {
			t.Fatalf("auto-update allowed for %+v", snapshot)
		}
	}
}

type closedWorkerConnection struct {
	net.Conn
}

func (closedWorkerConnection) Read([]byte) (int, error) { return 0, net.ErrClosed }

func TestOwnedSessionWaitsForCleanupOnLocalClose(t *testing.T) {
	done := make(chan struct{})
	result := make(chan error, 1)
	conn := &ownedSessionConn{Conn: closedWorkerConnection{}, done: done}
	go func() {
		_, err := conn.Read(nil)
		result <- err
	}()
	select {
	case <-result:
		t.Fatal("worker reported stopped before cleanup completed")
	case <-time.After(20 * time.Millisecond):
	}
	close(done)
	select {
	case err := <-result:
		if err != net.ErrClosed {
			t.Fatalf("read returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cleanup completion did not unblock read")
	}
}
