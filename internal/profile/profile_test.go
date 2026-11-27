package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestXrayJSONIsTheOnlySupportedProfile(t *testing.T) {
	p, err := Load("testdata/xray-warp.json")
	if err != nil || !p.Supported() {
		t.Fatalf("valid Xray profile rejected: %v", err)
	}
	if _, err := p.XrayProxyConfig(17890); err != nil {
		t.Fatalf("Xray proxy config rejected: %v", err)
	}
	for _, input := range []string{"[Interface]\nPrivateKey = synthetic", `{"type":"wireguard","wireguard":"synthetic"}`} {
		if _, err := Parse([]byte(input)); err == nil {
			t.Fatal("standalone WireGuard profile accepted")
		}
	}
}

func TestCatalogPreservesSelectedXrayProfileAfterSkippingOldEntries(t *testing.T) {
	p, err := Load("testdata/xray-warp.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := json.Marshal(Catalog{
		Selected: 1,
		Entries:  []Entry{{Name: "old", Profile: Profile{Type: "wireguard"}}, {Name: "Xray", Profile: p}},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, value, 0600); err != nil {
		t.Fatal(err)
	}
	catalog, err := LoadCatalog(path)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Selected != 0 || len(catalog.Entries) != 1 || catalog.Entries[0].Name != "Xray" {
		t.Fatal("saved Xray selection lost")
	}
}
