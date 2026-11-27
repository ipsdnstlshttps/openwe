package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type requestFixture func(*http.Request) (*http.Response, error)

func (f requestFixture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSignedReleaseDownload(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	z := gzip.NewWriter(&archive)
	bundle := tar.NewWriter(z)
	for _, name := range names {
		if err := bundle.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(name)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(bundle, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := bundle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	message := fmt.Sprintf("version 0.2.0\nplatform darwin-arm64\nxray-version 26.11.9\nsize %d\n%s %x\n", archive.Len(), ArchiveName, sha256.Sum256(archive.Bytes()))
	for _, name := range names {
		message += fmt.Sprintf("%s %x\n", name, sha256.Sum256([]byte(name)))
	}
	sign := func(payload string) []byte {
		t.Helper()
		sum := sha256.Sum256([]byte(payload))
		data, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	sig := sign(message)
	if _, err := VerifyManifest(&key.PublicKey, []byte(message+"\n"), sig); err == nil {
		t.Fatal("tampering accepted")
	}
	bad := strings.ReplaceAll(message, "26.11.9", "26.7.28")
	if _, err := VerifyManifest(&key.PublicKey, []byte(bad), sign(bad)); err == nil {
		t.Fatal("incompatible Xray accepted")
	}

	payload := archive.Bytes()
	c := Client{Repo: "owner/openwe", Key: &key.PublicKey, HTTP: &http.Client{Transport: requestFixture(func(req *http.Request) (*http.Response, error) {
		var data []byte
		switch filepath.Base(req.URL.Path) {
		case "latest":
			data = fmt.Appendf(nil, `{"tag_name":"v0.2.0","assets":[{"name":"%s","size":%d}]}`, ArchiveName, len(payload))
		case ManifestName:
			data = []byte(message)
		case SignatureName:
			data = sig
		case ArchiveName:
			data = payload
		default:
			t.Fatal(req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}}
	if !c.Available() {
		t.Skip("release is for macOS arm64")
	}
	update, err := c.Check(t.Context(), "0.1.2")
	if err != nil || update == nil || update.Version != "0.2.0" {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := c.Download(t.Context(), *update, dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != name {
			t.Fatal(name, err)
		}
	}
	payload = bytes.Clone(payload)
	payload[0] ^= 1
	if err := c.Download(t.Context(), *update, t.TempDir()); err == nil {
		t.Fatal("damaged archive accepted")
	}
	if update, err := c.Check(t.Context(), "0.2.1"); err != nil || update != nil {
		t.Fatal("downgrade accepted", err)
	}
}
