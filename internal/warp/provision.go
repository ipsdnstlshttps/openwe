package warp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"openwe/internal/filelock"
	"openwe/internal/profile"
)

type Probe func(context.Context, profile.Profile) error

// Prepare persists one registration and only publishes profiles that pass Probe.
func Prepare(ctx context.Context, directory string, probe Probe) (profile.Profile, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return profile.Profile{}, errors.New("WARP: не удалось создать каталог профиля")
	}
	lock, err := filelock.TryOpen(filepath.Join(directory, "warp.lock"))
	if filelock.IsContended(err) {
		return profile.Profile{}, errors.New("WARP: подготовка профиля уже выполняется")
	}
	if err != nil {
		return profile.Profile{}, errors.New("WARP: не удалось открыть блокировку генерации")
	}
	defer lock.Close()
	return prepareLocked(ctx, directory, NewClient(), probe)
}

func prepareLocked(ctx context.Context, directory string, client *Client, probe Probe) (profile.Profile, error) {
	target := filepath.Join(directory, profile.GeneratedWARPFilename)
	if p, err := profile.Load(target); err == nil {
		return p, nil
	} else if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		return profile.Profile{}, errors.New("WARP: сохранённый профиль не удалось прочитать")
	}

	var registration Registration
	regPath := filepath.Join(directory, "warp-registration.json")
	data, err := os.ReadFile(regPath)
	switch {
	case os.IsNotExist(err):
		registration, err = client.Register(ctx)
		if err != nil {
			return profile.Profile{}, err
		}
		if err := savePrivateJSON(regPath, registration); err != nil {
			return profile.Profile{}, err
		}
	case err != nil || len(data) > 4096 || json.Unmarshal(data, &registration) != nil:
		return profile.Profile{}, errors.New("WARP: не удалось прочитать сохранённую регистрацию")
	}

	credentials, err := client.Enable(ctx, registration)
	if err != nil {
		return profile.Profile{}, err
	}
	var lastErr error
	for _, serverName := range []string{"www.google.com", "www.cloudflare.com", "www.youtube.com"} {
		if err := ctx.Err(); err != nil {
			return profile.Profile{}, err
		}
		initial, err := initialPacket(ctx, serverName)
		if err != nil {
			return profile.Profile{}, err
		}
		p, err := candidate(registration, credentials, initial)
		if err != nil {
			return profile.Profile{}, err
		}
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		lastErr = probe(probeCtx, p)
		cancel()
		if lastErr == nil {
			if err := ctx.Err(); err != nil {
				return profile.Profile{}, err
			}
			return p, savePrivateJSON(target, p)
		}
	}
	return profile.Profile{}, fmt.Errorf("WARP: ни один из трёх профилей не прошёл проверку Xray: %w", lastErr)
}

// The outbound layout and defaults follow SolverNA/warp-xray-generator.
func candidate(registration Registration, credentials Credentials, initial []byte) (profile.Profile, error) {
	type noise struct {
		Type   string `json:"type"`
		Packet string `json:"packet"`
		Delay  string `json:"delay"`
	}
	noises := []noise{{Type: "hex", Packet: hex.EncodeToString(initial), Delay: "1-2"}}
	for range 8 {
		noises = append(noises, noise{Type: "rand", Packet: "23-911", Delay: "1-3"})
	}
	allowed := []string{"0.0.0.0/0"}
	for _, prefix := range credentials.Addresses {
		if prefix.Addr().Is6() {
			allowed = append(allowed, "::/0")
			break
		}
	}
	raw, err := json.Marshal(map[string]any{
		"outbounds": []any{
			map[string]any{
				"protocol": "wireguard", "tag": "warp",
				"settings": map[string]any{
					"secretKey": registration.PrivateKey, "address": credentials.Addresses, "mtu": 1280,
					"peers": []any{map[string]any{
						"endpoint": netip.MustParseAddrPort("162.159.192.1:500"), "publicKey": credentials.PeerKey,
						"allowedIPs": allowed, "keepAlive": 5,
					}},
				},
				"streamSettings": map[string]any{"sockopt": map[string]any{"dialerProxy": "noise-out"}},
			},
			map[string]any{"protocol": "freedom", "tag": "noise-out", "settings": map[string]any{"noises": noises}},
		},
	})
	if err != nil {
		return profile.Profile{}, errors.New("WARP: не удалось собрать конфиг Xray")
	}
	return profile.Parse(raw)
}

func savePrivateJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".warp-*")
	if err != nil {
		return errors.New("WARP: не удалось подготовить файл профиля")
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(value); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || os.Rename(f.Name(), path) != nil {
		return errors.New("WARP: не удалось сохранить данные профиля")
	}
	return nil
}
