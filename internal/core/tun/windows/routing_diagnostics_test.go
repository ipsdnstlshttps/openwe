package windows

import (
	"strings"
	"testing"
)

func TestRoutingDiagnosticsReportsOnlyCounters(t *testing.T) {
	var d routingDiagnostics
	if _, ok := d.summary(); ok {
		t.Fatal("unexpected empty diagnostic")
	}
	for _, line := range []string{
		"app/dispatcher: Hit route rule: [egg-warp-domain] so taking detour [warp] for [udp:video.example:443]",
		"app/dispatcher: Hit route rule: [egg-warp-ip] so taking detour [vless] for [tcp:192.0.2.2:443]",
		"proxy/freedom: connection opened to tcp:test.example:443",
		"proxy/freedom: failed to open connection to tcp:192.0.2.3:443",
		"skipped network event, example-secret",
	} {
		_, _ = d.Write([]byte{routingEvent(line)})
	}
	got, ok := d.summary()
	if !ok || !strings.Contains(got.Message, "домены 1, IP 1; прямой TCP: открыто 1, ошибок 1") {
		t.Fatalf("unexpected summary: %#v", got)
	}
	for _, private := range []string{"192.0.2.", ".example", "example-secret"} {
		if strings.Contains(got.Message, private) {
			t.Fatalf("raw Xray output in summary: %q", got.Message)
		}
	}
}
