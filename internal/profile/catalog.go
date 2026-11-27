package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"openwe/internal/filelock"
)

type Entry struct {
	ID      string  `json:"id,omitempty"`
	Name    string  `json:"name"`
	Profile Profile `json:"profile"`
}

const BuiltinWARP = "warp"
const MaxProfiles = 100
const maxCatalogSize = 1024 * 1024

type Catalog struct {
	Selected int     `json:"selected"`
	Entries  []Entry `json:"profiles"`
	revision [sha256.Size]byte
}

var ErrCatalogChanged = errors.New("список профилей изменён в другом окне; откройте Openwe заново")

func CatalogPath() (string, error) {
	p, err := DefaultPath()
	return filepath.Join(filepath.Dir(p), "profiles.json"), err
}
func SafeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 64 {
		r = r[:64]
	}
	return string(r)
}
func LoadCatalog(path string) (Catalog, error) {
	var c Catalog
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCatalogSize {
		return c, errors.New("некорректный файл списка профилей")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCatalogSize+1))
	if err != nil || len(data) > maxCatalogSize {
		return c, errors.New("не удалось прочитать список профилей")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF || !validCatalogSelection(c) || len(c.Entries) > MaxProfiles {
		return Catalog{}, errors.New("некорректный список профилей")
	}
	result := Catalog{Selected: -1, revision: sha256.Sum256(data)}
	for i, entry := range c.Entries {
		builtin := entry.ID == BuiltinWARP
		if !builtin && !entry.Profile.Supported() {
			continue
		}
		if builtin && entry.Profile.Type != "" && entry.Profile.Type != "xray-warp" ||
			entry.Profile.Type != "" && entry.Profile.Validate() != nil {
			return Catalog{}, errors.New("повреждён профиль в списке")
		}
		if c.Selected == i {
			result.Selected = len(result.Entries)
		}
		entry.Name = SafeName(entry.Name)
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

func validCatalogSelection(c Catalog) bool {
	return c.Selected >= -1 && c.Selected < len(c.Entries)
}

func SaveCatalog(path string, c *Catalog) error {
	data, err := json.Marshal(c)
	if err != nil || len(data) > maxCatalogSize || len(c.Entries) > MaxProfiles || !validCatalogSelection(*c) {
		return errors.New("список профилей превышает допустимый размер")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := filelock.TryOpen(path + ".lock")
	if filelock.IsContended(err) {
		return ErrCatalogChanged
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := LoadCatalog(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if current.revision != c.revision {
		return ErrCatalogChanged
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".profiles-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	c.revision = sha256.Sum256(data)
	return nil
}
