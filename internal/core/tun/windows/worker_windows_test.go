package windows

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"testing"
	"time"

	"openwe/internal/profile"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case WorkerCommand:
			os.Exit(RunWorker(filepath.Dir(os.Args[0]), os.Stdin, os.Stdout))
		case "run":
			os.Exit(runTestXray())
		case "--test-installed-tun-client":
			os.Exit(runInstalledTestClient())
		}
	}
	os.Exit(m.Run())
}

// The replacement process behaves like Xray's console lifecycle without
// opening sockets, loading Wintun or modifying routes.
func runTestXray() int {
	config, err := io.ReadAll(io.LimitReader(os.Stdin, maxWorkerRequest))
	if err != nil || !bytes.Contains(config, []byte(`"protocol":"tun"`)) {
		return 1
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	fmt.Println("[Warning] core: Xray 26.11.9 started")
	if err := os.WriteFile("test-xray.ready", nil, 0600); err != nil {
		return 1
	}
	select {
	case <-interrupt:
		if err := os.WriteFile("test-xray.closed", nil, 0600); err != nil {
			return 1
		}
		return 0
	case <-time.After(30 * time.Second):
		return 1
	}
}

func TestWorkerClosesXrayOnEOF(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"openwe.exe", "xray.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err := profile.ImportVLESS("vless://00000000-0000-4000-8000-000000000001@edge.example:443?security=tls")
	if err != nil {
		t.Fatal(err)
	}
	worker, err := startWorker(filepath.Join(dir, "openwe.exe"), workerRequest{
		Profile: nodes[0].Entry.Profile, Peer: netip.MustParseAddr("192.0.2.10"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := worker.shutdown(stop); err != nil {
			t.Error(err)
		}
	})
	readyTimeout := time.NewTimer(10 * time.Second)
	defer readyTimeout.Stop()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "test-xray.ready")); err == nil {
			break
		}
		select {
		case <-worker.done:
			t.Fatalf("worker exited before startup: %v", worker.err)
		case <-readyTimeout.C:
			t.Fatal("worker did not start test Xray")
		case <-poll.C:
		}
	}
	stop, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := worker.shutdown(stop); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test-xray.closed")); err != nil {
		t.Fatal("Xray did not execute graceful shutdown")
	}
}
