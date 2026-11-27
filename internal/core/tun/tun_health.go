package tun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"openwe/internal/core"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const BackgroundHealthTimeout = 8 * time.Second

type HTTPSResult struct {
	Latency time.Duration
	Err     error
}

func CheckProfileHTTPS(ctx context.Context, kind string) (time.Duration, error) {
	target := core.HealthURL
	if kind == "xray-warp" {
		target = core.WarpTraceURL
	}
	return CheckTUNHTTPS(ctx, target)
}

func CheckProfileHTTPSInBackground(ctx context.Context, kind string) (<-chan HTTPSResult, func()) {
	probe, cancel := context.WithTimeout(ctx, BackgroundHealthTimeout)
	result := make(chan HTTPSResult, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		latency, err := CheckProfileHTTPS(probe, kind)
		result <- HTTPSResult{Latency: latency, Err: err}
	}()
	return result, func() {
		cancel()
		<-done
	}
}

// CheckTUNHTTPS verifies the tunnel via the system IPv4 route without
// environment proxies. Platform adapters check IPv6 routes separately.
func CheckTUNHTTPS(ctx context.Context, target string) (time.Duration, error) {
	return checkTUNHTTPS(ctx, target, "tcp4", "IPv4")
}

// CheckTUNHTTPSIPv6 verifies real IPv6 HTTPS traffic via the system routes.
func CheckTUNHTTPSIPv6(ctx context.Context, target string) (time.Duration, error) {
	return checkTUNHTTPS(ctx, target, "tcp6", "IPv6")
}

func checkTUNHTTPS(ctx context.Context, target, network, family string) (time.Duration, error) {
	const (
		dns int32 = iota + 1
		tcp
		tls
		httpResponse
	)
	var phase atomic.Int32
	phase.Store(tcp)
	trace := &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { phase.Store(dns) },
		ConnectStart:      func(string, string) { phase.Store(tcp) },
		TLSHandshakeStart: func() { phase.Store(tls) },
		GotConn:           func(httptrace.GotConnInfo) { phase.Store(httpResponse) },
	}
	dialer := &net.Dialer{Timeout: 12 * time.Second}
	transport := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 15 * time.Second, DialContext: func(ctx context.Context, _ string, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, address)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, target, nil)
	if err != nil {
		return 0, errors.New("не удалось подготовить HTTPS-проверку TUN")
	}
	started := time.Now()
	response, err := client.Do(req)
	elapsed := time.Since(started)
	if err != nil {
		step := map[int32]string{dns: "DNS", tcp: "TCP", tls: "TLS", httpResponse: "ответ HTTP"}[phase.Load()]
		reason := "ошибка"
		var timeout net.Error
		switch {
		case errors.As(err, &timeout) && timeout.Timeout():
			reason = "таймаут"
		case errors.Is(err, syscall.ECONNRESET):
			reason = "соединение сброшено"
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			reason = "соединение закрыто до завершения проверки"
		}
		return 0, fmt.Errorf("HTTPS по %s: %s на этапе %s (%s)", family, reason, step, elapsed.Round(time.Millisecond))
	}
	defer response.Body.Close()
	if target == core.WarpTraceURL {
		body, err := io.ReadAll(io.LimitReader(response.Body, 8192))
		trace := "\n" + string(body) + "\n"
		if err != nil || response.StatusCode != http.StatusOK ||
			(!strings.Contains(trace, "\nwarp=on\n") && !strings.Contains(trace, "\nwarp=plus\n")) {
			return 0, errors.New("HTTPS через TUN ответил, но Cloudflare trace не подтвердил WARP")
		}
		return elapsed, nil
	}
	if response.StatusCode != http.StatusNoContent {
		return 0, fmt.Errorf("HTTPS по %s: HTTP %d вместо 204 (%s)", family, response.StatusCode, elapsed.Round(time.Millisecond))
	}
	return elapsed, nil
}
