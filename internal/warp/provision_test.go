package warp

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"openwe/internal/profile"
)

func TestInitialContainsFreshQUICClientHello(t *testing.T) {
	ctx := context.Background()
	const name = "www.example.com"
	packet, err := initialPacket(ctx, name)
	if err != nil || len(packet) != initialSize {
		t.Fatalf("Initial size %d: %v", len(packet), err)
	}
	other, err := initialPacket(ctx, name)
	if err != nil || bytes.Equal(packet, other) {
		t.Fatal("Initial was not regenerated")
	}
	const pnOffset = 26
	aead, iv, hp := initialKeys(packet[6:14])
	var mask [aes.BlockSize]byte
	hp.Encrypt(mask[:], packet[pnOffset+4:pnOffset+4+aes.BlockSize])
	packet[0] ^= mask[0] & 0x0f
	packet[pnOffset] ^= mask[1]
	packet[pnOffset+1] ^= mask[2]
	payload, err := aead.Open(nil, iv, packet[pnOffset+2:], packet[:pnOffset+2])
	if err != nil || len(payload) < 4 || payload[0] != 6 || payload[1] != 0 {
		t.Fatalf("invalid QUIC CRYPTO frame: %v", err)
	}
	helloSize := int(binary.BigEndian.Uint16(payload[2:4]) & 0x3fff)
	if len(payload) < 4+helloSize {
		t.Fatal("truncated TLS ClientHello")
	}
	parsed := false
	server := tls.QUICServer(&tls.QUICConfig{TLSConfig: &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			parsed = hello.ServerName == name && len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == "h3"
			return nil, errors.New("ClientHello parsed")
		},
	}})
	defer server.Close()
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_ = server.HandleData(tls.QUICEncryptionLevelInitial, payload[4:4+helloSize])
	if !parsed {
		t.Fatal("Go TLS did not recognize the generated ClientHello")
	}
}

func TestPrepareResumesActivationAndSavesOnlyWorkingCandidate(t *testing.T) {
	const peer = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
	ctx := context.Background()
	dir := t.TempDir()
	client := NewClient()
	var registrations, activations, probes int
	client.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		status := http.StatusOK
		var payload string
		if req.Method == http.MethodPost {
			registrations++
			payload = `{"result":{"id":"synthetic-id","token":"synthetic-token"}}`
		} else {
			activations++
			payload = `{"result":{"config":{"peers":[{"public_key":"` + peer + `"}],"interface":{"addresses":{"v4":"192.0.2.2"}}}}}`
			if activations == 1 {
				status = http.StatusServiceUnavailable
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	probe := func(_ context.Context, p profile.Profile) error {
		probes++
		if _, err := p.XrayProxyConfig(17890); err != nil {
			t.Fatal(err)
		}
		if probes == 1 {
			return errors.New("first candidate failed")
		}
		return nil
	}
	if _, err := prepareLocked(ctx, dir, client, probe); err == nil {
		t.Fatal("activation unexpectedly succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, profile.GeneratedWARPFilename)); !os.IsNotExist(err) {
		t.Fatal("unverified profile was published")
	}
	if _, err := prepareLocked(ctx, dir, client, probe); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareLocked(ctx, dir, client, probe); err != nil {
		t.Fatal(err)
	}
	if registrations != 1 || activations != 2 || probes != 2 {
		t.Fatalf("registrations=%d activations=%d probes=%d", registrations, activations, probes)
	}
	for _, name := range []string{"warp-registration.json", profile.GeneratedWARPFilename} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatalf("%s permissions were not private: %v", name, err)
		}
	}
}
