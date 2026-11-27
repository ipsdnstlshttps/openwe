package release

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type cached struct {
	Manifest, Signature []byte
	Tag                 string
}

func (c Client) CheckCached(ctx context.Context, current string, force bool) (*Update, error) {
	if !c.Available() {
		return nil, ErrUnavailable
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return c.Check(ctx, current)
	}
	id := sha256.Sum256([]byte(c.Repo))
	path := filepath.Join(dir, "egg", fmt.Sprintf("release-%x.json", id[:8]))
	if !force {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() < 32<<10 && time.Since(info.ModTime()) < 24*time.Hour {
			data, err := os.ReadFile(path)
			var result cached
			if err == nil && json.Unmarshal(data, &result) == nil {
				if result.Tag == "" {
					return nil, nil
				}
				manifest, err := VerifyManifest(c.Key, result.Manifest, result.Signature)
				if err == nil && newer(manifest.Version, current) {
					return c.makeUpdate(result.Tag, manifest, result.Manifest, result.Signature)
				}
			}
		}
	}
	update, err := c.Check(ctx, current)
	if ctx.Err() == nil {
		value := cached{}
		if update != nil {
			value = update.cache
		}
		saveCache(path, value)
	}
	return update, err
}

func saveCache(path string, value cached) {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".release-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
