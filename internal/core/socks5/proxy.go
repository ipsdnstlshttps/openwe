// Package socks5 provides a loopback SOCKS5 session and profile testing without system changes.
package socks5

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"openwe/internal/core"
	"openwe/internal/core/xray"
	"openwe/internal/profile"
)

const DefaultEndpoint = "127.0.0.1:17890"

type Proxy struct {
	Binary     string
	ListenAddr string
	probeURL   string // overridden only by hermetic tests
	opMu       sync.Mutex
	mu         sync.Mutex
	cmd        *exec.Cmd
	done       chan struct{}
	state      core.Snapshot
}

func (s *Proxy) Snapshot() core.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := s.state
	result.Mode = "proxy"
	if result.State == "" {
		result.State = "disconnected"
	}
	return result
}
func (s *Proxy) setError(id, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = core.Snapshot{State: "error", ProfileID: id, Error: message}
}

func (s *Proxy) Probe(ctx context.Context) (core.Info, error) {
	return xray.Probe(ctx, s.Binary)
}

func (s *Proxy) Validate(ctx context.Context, p profile.Profile) error {
	return xray.ValidateProfile(ctx, s.Binary, p)
}

// Start runs only a loopback SOCKS5 proxy. It never applies TUN, system proxy,
// routes, DNS or firewall settings. connected means a real proxied HTTPS check
// succeeded, not system-wide protection or continuous endpoint monitoring.
func (s *Proxy) Start(ctx context.Context, p profile.Profile) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	if s.cmd != nil {
		s.mu.Unlock()
		return errors.New("ядро уже запущено")
	}
	id := core.ProfileID(p)
	s.state = core.Snapshot{State: "starting", ProfileID: id}
	s.mu.Unlock()
	fail := func(err error) error { s.setError(id, err.Error()); return err }
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if err := s.Validate(ctx, p); err != nil {
		return fail(err)
	}
	endpoint := s.ListenAddr
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	host, portText, err := net.SplitHostPort(endpoint)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || host != "127.0.0.1" || port < 1 || port > 65535 {
		return fail(errors.New("локальный прокси должен слушать 127.0.0.1 с допустимым портом"))
	}
	// Fail before launching if the port is already owned by another instance.
	reservation, err := net.Listen("tcp", endpoint)
	if err != nil {
		return fail(errors.New("порт локального прокси занят"))
	}
	reservation.Close()
	config, err := p.XrayProxyConfig(uint16(port))
	if err != nil {
		return fail(err)
	}
	data, err := json.Marshal(config)
	if err != nil {
		return fail(errors.New("не удалось подготовить конфигурацию"))
	}
	dir, err := os.MkdirTemp("", "egg-session-")
	if err != nil {
		return fail(errors.New("не удалось создать временную конфигурацию"))
	}
	path := filepath.Join(dir, "config.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		os.RemoveAll(dir)
		return fail(errors.New("не удалось сохранить временную конфигурацию"))
	}
	if ctx.Err() != nil {
		os.RemoveAll(dir)
		return fail(errors.New("подключение отменено"))
	}
	cmd := exec.Command(s.Binary, "run", "-c", path)
	cmd.Dir = dir
	xray.ConfigureProcess(cmd)
	if err = cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return fail(errors.New("не удалось запустить Xray"))
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.done = done
	s.state.Endpoint = endpoint
	s.mu.Unlock()
	go func() {
		cmd.Wait()
		os.RemoveAll(dir)
		s.mu.Lock()
		s.cmd = nil
		if s.state.State == "stopping" {
			s.state = core.Snapshot{State: "disconnected"}
		} else {
			s.state = core.Snapshot{State: "error", ProfileID: id, Error: "процесс Xray завершился"}
		}
		close(done)
		s.mu.Unlock()
	}()
	abort := func(message string) error {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cleanupCancel()
		s.stopLocked(cleanupCtx)
		return fail(errors.New(message))
	}
	if err := waitProxy(ctx, done, endpoint); err != nil {
		return abort(err.Error())
	}

	target := s.probeURL
	if target == "" {
		target = core.HealthURL
		if p.Type == "xray-warp" {
			target = core.WarpTraceURL
		}
	}
	proxyURL := &url.URL{Scheme: "socks5h", Host: endpoint}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSHandshakeTimeout: 25 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return abort("не удалось подготовить проверку подключения")
	}
	probeStart := time.Now()
	response, err := client.Do(request)
	latency := time.Since(probeStart)
	if err != nil {
		if ctx.Err() != nil {
			return abort("подключение отменено или превышено время ожидания")
		}
		return abort("Xray запустил SOCKS5, но HTTPS через выбранный профиль не прошёл")
	}
	if target == core.WarpTraceURL {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 8192))
		response.Body.Close()
		trace := "\n" + string(body) + "\n"
		if readErr != nil || response.StatusCode != http.StatusOK ||
			(!strings.Contains(trace, "\nwarp=on\n") && !strings.Contains(trace, "\nwarp=plus\n")) {
			return abort("HTTPS ответил, но Cloudflare trace не подтвердил WARP")
		}
	} else {
		response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			return abort("проверочный сервер не подтвердил соединение через прокси")
		}
	}
	s.mu.Lock()
	select {
	case <-done:
		s.mu.Unlock()
		return fail(errors.New("Xray завершился во время проверки"))
	default:
	}
	s.state = core.Snapshot{State: "connected", ProfileID: core.ProfileID(p), Endpoint: endpoint, CheckedAt: time.Now(), ConnectedAt: time.Now(), Latency: latency}
	s.mu.Unlock()
	return nil
}

// Stop only targets the process started by this adapter and waits for its cleanup.
func (s *Proxy) Stop(ctx context.Context) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.stopLocked(ctx)
}
func (s *Proxy) stopLocked(ctx context.Context) error {
	s.mu.Lock()
	cmd, done := s.cmd, s.done
	if cmd == nil {
		s.state = core.Snapshot{State: "disconnected"}
		s.mu.Unlock()
		return nil
	}
	s.state.State = "stopping"
	s.mu.Unlock()
	cmd.Process.Signal(os.Interrupt)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		cmd.Process.Kill()
	case <-ctx.Done():
		cmd.Process.Kill()
	}
	select {
	case <-done:
		return nil
	case <-time.After(2 * time.Second):
		return errors.New("не удалось дождаться остановки " + "Xray")
	}
}

// TestProfile uses a separate loopback proxy, never system routes or DNS.
func (s *Proxy) TestProfile(ctx context.Context, p profile.Profile) (time.Duration, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	endpoint := listener.Addr().String()
	listener.Close()
	probe := &Proxy{Binary: s.Binary, ListenAddr: endpoint, probeURL: s.probeURL}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		probe.Stop(stop)
	}()
	if err = probe.Start(ctx, p); err != nil {
		return 0, err
	}
	return probe.Snapshot().Latency, nil
}

func waitProxy(ctx context.Context, done <-chan struct{}, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return errors.New("Xray завершился до готовности прокси")
		case <-ctx.Done():
			return errors.New("Xray не открыл локальный SOCKS5")
		case <-ticker.C:
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", endpoint)
			if err == nil {
				conn.Close()
				return nil
			}
		}
	}
}
