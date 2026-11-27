//go:build darwin

package macos

import (
	"strings"
	"testing"
)

func TestDiagnosticsNeverReturnsRawSecrets(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"authentication failed: password=SENSITIVE endpoint=192.0.2.1", "авторизацию"},
		{"x509: bad certificate for secret.example SENSITIVE", "TLS"},
		{"timeout SENSITIVE 192.0.2.1", "QUIC/UDP"},
	}
	for _, test := range cases {
		d := &diagnostics{}
		d.Write([]byte(test.raw))
		reason := d.Reason()
		if !strings.Contains(reason, test.want) || strings.Contains(reason, "SENSITIVE") || strings.Contains(reason, "192.0.2.1") || strings.Contains(reason, "secret.example") {
			t.Fatal("unsafe or incorrect diagnostic category")
		}
	}
	d := &diagnostics{}
	d.Write([]byte("raw unrecognized SENSITIVE"))
	if d.Reason() != "" {
		t.Fatal("raw unknown diagnostics retained")
	}
}

func TestWorkerDiagnosticsHaveUsefulSafeStages(t *testing.T) {
	for _, code := range []string{"binary-read", "config-read", "binary-integrity", "temp-directory", "session-write", "core-exec"} {
		d := &diagnostics{}
		d.Write([]byte("egg-worker: " + code + "\n"))
		if d.Reason() == "" {
			t.Errorf("missing diagnostic: %s", code)
		}
		before := d.Reason()
		d.Write([]byte("egg-worker: core-exit\n"))
		if d.Reason() != before {
			t.Fatal("exit marker erased original cause")
		}
	}
}

func TestTUNReadinessWaitsForDNSSetup(t *testing.T) {
	d := &diagnostics{started: make(chan struct{})}
	d.Write([]byte("[Warning] core: Xray 26.11.9 started\n"))
	select {
	case <-d.started:
		t.Fatal("core startup mistaken for DNS readiness")
	default:
	}
	d.Write([]byte("egg-worker: network-ready\n"))
	select {
	case <-d.started:
	default:
		t.Fatal("network readiness ignored")
	}
}

func TestFragmentedNetworkReadyAndSessionCleanup(t *testing.T) {
	d := &diagnostics{started: make(chan struct{})}
	for _, b := range []byte("egg-worker: network-ready\n") {
		d.Write([]byte{b})
	}
	select {
	case <-d.started:
	default:
		t.Fatal("fragmented readiness ignored")
	}
	for _, b := range []byte("egg-worker: session-clean\n") {
		d.Write([]byte{b})
	}
	if !d.CleanExit() || d.Reason() != "" {
		t.Fatal("fragmented cleanup was not recognized")
	}
}

func TestDirectDiagnosticsForwardsCountsWithoutDestinations(t *testing.T) {
	d := &diagnostics{}
	l := &xrayWorkerLog{control: d}
	l.Write([]byte("app/dispatcher: taking detour [lan-"))
	l.Write([]byte("direct] for [tcp:private.example:443]\n"))
	l.Write([]byte("proxy/freedom: connection opened to tcp:private.example:443\n"))
	l.Write([]byte("failed to open connection to tcp:private.example:443 > network is un"))
	l.Write([]byte("reachable\n"))
	l.Write([]byte("taking detour [warp] for a DNS query\n"))
	l.Write([]byte("Hit route rule: [egg-warp-domain] so taking detour [warp] for [tcp:private.example:443]\n"))
	if got := d.DirectSummary(); got != "Xray direct: выбрано 1, TCP открыто 1, ошибок открытия TCP 1; сеть недоступна 1\n  Xray WARP по routes.txt: домены 1, IP 0" {
		t.Fatalf("unexpected summary: %s", got)
	}
}
