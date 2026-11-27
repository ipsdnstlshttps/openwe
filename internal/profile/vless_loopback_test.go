package profile

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func startXrayFixture(t *testing.T, binary string, config map[string]any, endpoint string) {
	t.Helper()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cmd := exec.CommandContext(ctx, binary, "run", "-c", "stdin:")
	cmd.Stdin = bytes.NewReader(raw)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(strings.TrimSpace(logs.String()))
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", endpoint, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("loopback Xray did not open its port")
}

func freeXrayPort(t *testing.T, host string) uint16 {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return uint16(l.Addr().(*net.TCPAddr).Port)
}

func TestXrayVLESSLoopbackTCPAndUDP(t *testing.T) {
	xray := os.Getenv("OPENWE_TEST_XRAY")
	if xray == "" {
		t.Skip("set OPENWE_TEST_XRAY to verify runtime transport")
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		name := "IPv4"
		if host == "::1" {
			name = "IPv6"
		}
		t.Run(name, func(t *testing.T) { testXrayVLESSLoopback(t, xray, host) })
	}
}

func testXrayVLESSLoopback(t *testing.T, xray, host string) {
	t.Helper()
	// Xray gets a test-only pin for the loopback fixture; production TLS rules stay unchanged.
	localTLS := httptest.NewTLSServer(http.NotFoundHandler())
	cert := localTLS.TLS.Certificates[0]
	localTLS.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	certPath, keyPath := filepath.Join(base, "cert.pem"), filepath.Join(base, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	const socksHost = "127.0.0.1"
	serverPort, socksPort := freeXrayPort(t, host), freeXrayPort(t, socksHost)
	for host == socksHost && serverPort == socksPort {
		socksPort = freeXrayPort(t, socksHost)
	}
	serverEndpoint := net.JoinHostPort(host, strconv.Itoa(int(serverPort)))
	socksEndpoint := net.JoinHostPort(socksHost, strconv.Itoa(int(socksPort)))
	web := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "loopback") }))
	web.Listener.Close()
	web.Listener, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	web.Start()
	defer web.Close()
	loop := net.ParseIP(host)
	ipRange, udpNetwork, addrType := host+"/128", "udp6", byte(4)
	if ip := loop.To4(); ip != nil {
		loop = ip
		ipRange, udpNetwork, addrType = host+"/32", "udp4", 1
	}
	echo, err := net.ListenUDP(udpNetwork, &net.UDPAddr{IP: loop})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	encryptionKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	params := base64.RawURLEncoding
	encrypt := "mlkem768x25519plus.native.1rtt." + params.EncodeToString(encryptionKey.PublicKey().Bytes())
	decrypt := "mlkem768x25519plus.native.600s." + params.EncodeToString(encryptionKey.Bytes())
	config := map[string]any{
		"inbounds": []any{map[string]any{"listen": host, "port": serverPort, "protocol": "vless",
			"settings": map[string]any{"clients": []any{map[string]any{"id": fixtureVLESS}}, "decryption": decrypt},
			"streamSettings": map[string]any{"network": "raw", "security": "tls", "tlsSettings": map[string]any{
				"certificates": []any{map[string]any{"certificateFile": certPath, "keyFile": keyPath}},
			}},
		}},
		"outbounds": []any{map[string]any{"protocol": "freedom", "settings": map[string]any{"finalRules": []any{
			map[string]any{"action": "allow", "network": "tcp", "ip": []string{ipRange}, "port": web.Listener.Addr().(*net.TCPAddr).Port},
			map[string]any{"action": "allow", "network": "udp", "ip": []string{ipRange}, "port": echo.LocalAddr().(*net.UDPAddr).Port},
		}}}},
	}
	startXrayFixture(t, xray, config, serverEndpoint)
	nodes, err := ImportVLESS(fmt.Sprintf("vless://%s@%s?type=tcp&security=tls&encryption=%s", fixtureVLESS, serverEndpoint, encrypt))
	if err != nil {
		t.Fatal(err)
	}
	client, err := nodes[0].Entry.Profile.XrayProxyConfig(socksPort)
	if err != nil {
		t.Fatal(err)
	}
	stream := client["outbounds"].([]any)[0].(map[string]any)["streamSettings"].(map[string]any)
	pin := sha256.Sum256(cert.Certificate[0])
	stream["tlsSettings"] = map[string]any{"pinnedPeerCertSha256": hex.EncodeToString(pin[:])}
	startXrayFixture(t, xray, client, socksEndpoint)

	t.Run("TCP", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), "/usr/bin/curl", "--noproxy", "", "--socks5-hostname", socksEndpoint, "--fail", "--silent", "--max-time", "5", web.URL)
		value, err := cmd.Output()
		if err != nil || string(value) != "loopback" {
			t.Fatalf("local HTTP over VLESS failed: %v", err)
		}
	})
	t.Run("UDP", func(t *testing.T) {
		echo.SetDeadline(time.Now().Add(5 * time.Second))
		go func() {
			buf := make([]byte, 256)
			n, from, err := echo.ReadFromUDP(buf)
			if err == nil {
				_, _ = echo.WriteToUDP(buf[:n], from)
			}
		}()
		control, err := net.DialTimeout("tcp", socksEndpoint, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer control.Close()
		control.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := control.Write([]byte{5, 1, 0}); err != nil {
			t.Fatal(err)
		}
		result := make([]byte, 2)
		if _, err = io.ReadFull(control, result); err != nil || !bytes.Equal(result, []byte{5, 0}) {
			t.Fatal("SOCKS5 negotiation", err)
		}
		if _, err = control.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
		answer := make([]byte, 10)
		if _, err = io.ReadFull(control, answer); err != nil || answer[1] != 0 || answer[3] != 1 {
			t.Fatal("SOCKS5 did not start UDP relay", err)
		}

		relay, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP(socksHost), Port: int(binary.BigEndian.Uint16(answer[8:10]))})
		if err != nil {
			t.Fatal(err)
		}
		defer relay.Close()
		relay.SetDeadline(time.Now().Add(5 * time.Second))
		request := append([]byte{0, 0, 0, addrType}, loop...)
		request = binary.BigEndian.AppendUint16(request, uint16(echo.LocalAddr().(*net.UDPAddr).Port))
		if _, err = relay.Write(append(request, []byte("packet")...)); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 128)
		n, err := relay.Read(reply)
		headerLen := 4 + len(loop) + 2
		if err != nil || n < headerLen || reply[3] != addrType || !bytes.Equal(reply[headerLen:n], []byte("packet")) {
			t.Fatal("VLESS loopback UDP failed", err, strconv.Itoa(n))
		}
	})
}
