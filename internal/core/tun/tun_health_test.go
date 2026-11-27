package tun

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTUNHTTPSIPv4Only(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	// An untrusted TLS endpoint must never pass, even if routing is correct.
	if latency, err := CheckTUNHTTPS(context.Background(), server.URL); err == nil || latency != 0 {
		t.Fatal("untrusted TLS accepted")
	}
	// IPv4 connectivity must work without a reachable IPv6 endpoint.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	plain.Listener.Close()
	plain.Listener = listener
	plain.Start()
	defer plain.Close()
	if latency, err := CheckTUNHTTPS(context.Background(), plain.URL); err != nil || latency <= 0 {
		t.Fatalf("HTTPS latency = %s, error = %v", latency, err)
	}
}

func TestTUNHTTPSIPv6(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable:", err)
	}
	server := &httptest.Server{
		Listener: listener,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})},
	}
	server.Start()
	defer server.Close()
	if _, err := CheckTUNHTTPSIPv6(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckTUNHTTPS(t.Context(), server.URL); err == nil {
		t.Fatal("IPv4 probe accepted an IPv6-only endpoint")
	}
}

func TestBackgroundHTTPSCheckStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, finish := CheckProfileHTTPSInBackground(ctx, "vless")
	finish()
	select {
	case checked := <-result:
		if checked.Err == nil || checked.Latency != 0 {
			t.Fatalf("canceled HTTPS returned %+v", checked)
		}
	default:
		t.Fatal("stopped probe did not finish")
	}
}
