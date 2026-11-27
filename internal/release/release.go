// Package release verifies and stages Openwe's own release assets.
package release

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var Repository, PublicKeyBase64 string // configured by the release build

const (
	ManifestName    = "openwe-darwin-arm64.manifest"
	SignatureName   = ManifestName + ".sig"
	ArchiveName     = "openwe-darwin-arm64.tar.gz"
	MaxArchiveSize  = 128 << 20
	maxManifestSize = 8192
	requiredXray    = "26.11.9"
)

var names = []string{"openwe", "xray", "install-bundle.sh"}
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

var ErrUnavailable = errors.New("канал обновлений для этой сборки недоступен")

type Manifest struct {
	Version string
	Size    int64
	hashes  map[string]string
}

type Update struct {
	Version, NotesURL string
	Size              int64
	archive           string
	manifest          Manifest
	cache             cached
}

type Client struct {
	Repo string
	Key  *rsa.PublicKey
	HTTP *http.Client
}

func Configured() Client {
	client := Client{}
	if !repoPattern.MatchString(Repository) {
		return client
	}
	data, err := base64.StdEncoding.DecodeString(PublicKeyBase64)
	if err != nil {
		return client
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return client
	}
	value, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := value.(*rsa.PublicKey)
	if err == nil && ok && key.N.BitLen() >= 2048 {
		client.Repo, client.Key = Repository, key
	}
	return client
}

func (c Client) Available() bool {
	return runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && c.Key != nil && repoPattern.MatchString(c.Repo)
}

func newer(candidate, current string) bool {
	if !versionPattern.MatchString(candidate) || !versionPattern.MatchString(current) {
		return false
	}
	a, b := strings.Split(candidate, "."), strings.Split(current, ".")
	for i := range a {
		ai, _ := strconv.Atoi(a[i])
		bi, _ := strconv.Atoi(b[i])
		if ai != bi {
			return ai > bi
		}
	}
	return false
}

func VerifyManifest(key *rsa.PublicKey, data, signature []byte) (Manifest, error) {
	fail := errors.New("не удалось подтвердить подпись и совместимость релиза")
	if key == nil || key.N.BitLen() < 2048 || len(data) > maxManifestSize {
		return Manifest{}, fail
	}
	sum := sha256.Sum256(data)
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature) != nil {
		return Manifest{}, fail
	}
	fields := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		field, value, ok := strings.Cut(scanner.Text(), " ")
		if !ok || strings.ContainsAny(value, " \t\r") || value == "" || fields[field] != "" {
			return Manifest{}, fail
		}
		fields[field] = value
	}
	size, err := strconv.ParseInt(fields["size"], 10, 64)
	if scanner.Err() != nil || err != nil || size <= 0 || size > MaxArchiveSize || len(fields) != 8 ||
		fields["platform"] != "darwin-arm64" || fields["xray-version"] != requiredXray || !versionPattern.MatchString(fields["version"]) {
		return Manifest{}, fail
	}
	hashes := map[string]string{}
	for _, name := range append([]string{ArchiveName}, names...) {
		hash := fields[name]
		if digest, err := hex.DecodeString(hash); err != nil || len(digest) != sha256.Size || strings.ToLower(hash) != hash {
			return Manifest{}, fail
		}
		hashes[name] = hash
	}
	return Manifest{Version: fields["version"], Size: size, hashes: hashes}, nil
}

func releaseHost(host string) bool {
	return host == "api.github.com" || host == "github.com" || host == "release-assets.githubusercontent.com" || host == "objects.githubusercontent.com"
}

func (c Client) get(ctx context.Context, address string, limit int64, output io.Writer) error {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" || !releaseHost(req.URL.Host) || req.URL.User != nil {
				return errors.New("небезопасное перенаправление загрузки")
			}
			return nil
		}}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("некорректный адрес релиза")
	}
	req.Header.Set("User-Agent", "Openwe")
	response, err := client.Do(req)
	if err != nil {
		return errors.New("не удалось связаться с GitHub Releases")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > limit {
		return errors.New("не удалось загрузить данные релиза")
	}
	n, err := io.Copy(output, io.LimitReader(response.Body, limit+1))
	if err != nil || n > limit {
		return errors.New("размер или содержимое релиза не прошли проверку")
	}
	return nil
}

func (c Client) Check(ctx context.Context, current string) (*Update, error) {
	if !c.Available() {
		return nil, ErrUnavailable
	}
	var data bytes.Buffer
	if err := c.get(ctx, "https://api.github.com/repos/"+c.Repo+"/releases/latest", 2<<20, &data); err != nil {
		return nil, err
	}
	var published struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
		Assets            []struct {
			Name string
			Size int64
		}
	}
	if err := json.Unmarshal(data.Bytes(), &published); err != nil || published.Draft || published.Prerelease {
		return nil, errors.New("GitHub вернул некорректный релиз")
	}
	version := strings.TrimPrefix(published.Tag, "v")
	if !versionPattern.MatchString(version) || !versionPattern.MatchString(current) {
		return nil, errors.New("некорректная версия релиза")
	}
	if !newer(version, current) {
		return nil, nil
	}
	prefix := "https://github.com/" + c.Repo + "/releases/"
	root := prefix + "download/" + url.PathEscape(published.Tag) + "/"
	data.Reset()
	if err := c.get(ctx, root+ManifestName, maxManifestSize, &data); err != nil {
		return nil, err
	}
	var signature bytes.Buffer
	if err := c.get(ctx, root+SignatureName, 8192, &signature); err != nil {
		return nil, err
	}
	manifest, err := VerifyManifest(c.Key, data.Bytes(), signature.Bytes())
	if err != nil || manifest.Version != version {
		return nil, errors.New("подпись или версия релиза не совпадает")
	}
	for _, asset := range published.Assets {
		if asset.Name == ArchiveName && asset.Size == manifest.Size {
			return c.makeUpdate(published.Tag, manifest, data.Bytes(), signature.Bytes())
		}
	}
	return nil, errors.New("проверенный комплект отсутствует в релизе")
}

func (c Client) makeUpdate(tag string, manifest Manifest, data, signature []byte) (*Update, error) {
	if strings.TrimPrefix(tag, "v") != manifest.Version {
		return nil, errors.New("подпись или версия релиза не совпадает")
	}
	root := "https://github.com/" + c.Repo + "/releases/"
	return &Update{
		Version: manifest.Version, Size: manifest.Size, NotesURL: root + "tag/" + url.PathEscape(tag),
		archive:  root + "download/" + url.PathEscape(tag) + "/" + ArchiveName,
		manifest: manifest, cache: cached{Manifest: data, Signature: signature, Tag: tag},
	}, nil
}

func (c Client) Download(ctx context.Context, release Update, directory string) error {
	if !c.Available() {
		return ErrUnavailable
	}
	f, err := os.CreateTemp(directory, ".download-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	hash := sha256.New()
	if err := c.get(ctx, release.archive, release.Size, io.MultiWriter(f, hash)); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != release.Size || hex.EncodeToString(hash.Sum(nil)) != release.manifest.hashes[ArchiveName] {
		return errors.New("контрольная сумма комплекта не совпала")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return unpack(f, release.manifest, directory)
}

func unpack(input io.Reader, manifest Manifest, directory string) error {
	z, err := gzip.NewReader(input)
	if err != nil {
		return errors.New("не удалось открыть комплект обновления")
	}
	defer z.Close()
	reader := tar.NewReader(z)
	seen := map[string]bool{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil || !containsName(header.Name) || header.Typeflag != tar.TypeReg || seen[header.Name] || header.Size <= 0 || header.Size > MaxArchiveSize {
			return errors.New("некорректное содержимое комплекта обновления")
		}
		seen[header.Name] = true
		hash := sha256.New()
		file, err := os.OpenFile(filepath.Join(directory, header.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.MultiWriter(hash, file), reader)
		if errs := errors.Join(err, file.Close()); errs != nil {
			return errs
		}
		if hex.EncodeToString(hash.Sum(nil)) != manifest.hashes[header.Name] {
			return fmt.Errorf("контрольная сумма %s не совпала", header.Name)
		}
	}
	if len(seen) != len(names) {
		return errors.New("комплект обновления неполный")
	}
	return nil
}

func containsName(name string) bool {
	for _, allowed := range names {
		if name == allowed {
			return true
		}
	}
	return false
}
