// Package warp prepares local Cloudflare WARP credentials for Xray.
package warp

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"sync/atomic"
	"time"
)

// Registration contains secrets. Persist it in the user profile store, never in logs.
type Registration struct {
	ID         string `json:"id"`
	Token      string `json:"token"`
	PrivateKey string `json:"private_key"`
}

type Credentials struct {
	PeerKey   string
	Addresses []netip.Prefix
}

type Client struct {
	http *http.Client
}

func NewClient() *Client {
	return &Client{http: &http.Client{
		Transport: registrationTransport(),
		Timeout:   8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// Register creates one registration. Persist its result before calling Enable,
// so a failed activation can be resumed without creating another registration.
func (c *Client) Register(ctx context.Context) (Registration, error) {
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Registration{}, errors.New("WARP: не удалось создать ключ")
	}
	body := map[string]string{
		"install_id": "", "fcm_token": "", "type": "Android", "locale": "en_US",
		"key": base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()),
		"tos": time.Now().UTC().Format(time.RFC3339),
	}
	var result struct{ ID, Token string }
	if err := c.request(ctx, http.MethodPost, "/reg", "", body, &result); err != nil {
		return Registration{}, err
	}
	if result.ID == "" || result.Token == "" {
		return Registration{}, errors.New("WARP: Cloudflare вернул неполные данные регистрации")
	}
	return Registration{ID: result.ID, Token: result.Token, PrivateKey: base64.StdEncoding.EncodeToString(private.Bytes())}, nil
}

func (c *Client) Enable(ctx context.Context, registration Registration) (Credentials, error) {
	if registration.ID == "" || registration.Token == "" {
		return Credentials{}, errors.New("WARP: нет данных регистрации для активации")
	}
	var result struct {
		Config struct {
			Peers []struct {
				Key string `json:"public_key"`
			}
			Interface struct{ Addresses struct{ V4, V6 string } }
		}
	}
	if err := c.request(ctx, http.MethodPatch, "/reg/"+url.PathEscape(registration.ID), registration.Token,
		map[string]bool{"warp_enabled": true}, &result); err != nil {
		return Credentials{}, err
	}
	cfg := result.Config
	v4, err := netip.ParseAddr(cfg.Interface.Addresses.V4)
	if err != nil || !v4.Is4() || len(cfg.Peers) != 1 {
		return Credentials{}, errors.New("WARP: Cloudflare вернул некорректный адрес или список пиров")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(cfg.Peers[0].Key)
	if err != nil || len(key) != 32 {
		return Credentials{}, errors.New("WARP: Cloudflare вернул некорректный ключ пира")
	}
	addresses := []netip.Prefix{netip.PrefixFrom(v4, 32)}
	if raw := cfg.Interface.Addresses.V6; raw != "" {
		v6, err := netip.ParseAddr(raw)
		if err != nil || !v6.Is6() || v6.Is4In6() || v6.Zone() != "" {
			return Credentials{}, errors.New("WARP: Cloudflare вернул некорректный IPv6")
		}
		addresses = append(addresses, netip.PrefixFrom(v6, 128))
	}
	return Credentials{PeerKey: cfg.Peers[0].Key, Addresses: addresses}, nil
}

// The registration contract follows SolverNA/warp-xray-generator (lib/warp.js).
func (c *Client) request(ctx context.Context, method, path, token string, body any, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return errors.New("WARP: не удалось собрать запрос")
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.cloudflareclient.com/v0i1909051800"+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("WARP: не удалось подготовить запрос")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	req.Header.Set("CF-Client-Version", "a-6.30-3596")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	var phase atomic.Int32
	const (
		dns = iota
		tcp
		tls
		responseHeaders
	)
	phase.Store(tcp)
	trace := &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { phase.Store(dns) },
		ConnectStart:      func(string, string) { phase.Store(tcp) },
		TLSHandshakeStart: func() { phase.Store(tls) },
		GotConn:           func(httptrace.GotConnInfo) { phase.Store(responseHeaders) },
	}
	started := time.Now()
	response, err := c.http.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		var dnsErr *net.DNSError
		var networkErr net.Error
		step := [...]string{"DNS", "TCP", "TLS", "ответ HTTP"}[phase.Load()]
		reason := "ошибка соединения"
		switch {
		case errors.Is(err, context.Canceled):
			return context.Canceled
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkErr) && networkErr.Timeout():
			reason = "таймаут"
		case errors.As(err, &dnsErr):
			step, reason = "DNS", "адрес API не разрешился"
		}
		return fmt.Errorf("WARP: Cloudflare %s — %s на этапе %s (%s)", method, reason, step, time.Since(started).Round(time.Millisecond))
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return fmt.Errorf("WARP: Cloudflare вернул HTTP %d на запрос %s", response.StatusCode, method)
	}
	envelope := struct{ Result any }{Result: result}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&envelope); err != nil {
		return errors.New("WARP: Cloudflare вернул некорректный JSON")
	}
	return nil
}
