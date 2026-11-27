package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

//go:embed download.ps1
var downloadTemplate string

func buildDownloadCommand(base, bundle, output string) error {
	location, err := url.Parse(base)
	if err != nil || location.Scheme != "https" || location.Hostname() == "" || location.User != nil || location.Fragment != "" || location.RawQuery != "" {
		return errors.New("provide an HTTPS release directory without credentials, query or fragment")
	}
	type asset struct {
		URL  string `json:"url"`
		Hash string `json:"sha256"`
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		return err
	}
	filename := filepath.Base(bundle)
	if !strings.HasSuffix(filename, "-windows-"+windowsArch+".cmd") ||
		!bytes.Contains(data, []byte("\r\n::OW_ARCH "+windowsArch+"\r\n")) {
		return errors.New("expected a Windows x64 installer bundle")
	}
	if filename == filepath.Base(output) {
		return errors.New("the download command must have a separate filename from its payloads")
	}
	metadata, err := json.Marshal(asset{URL: location.JoinPath(filename).String(), Hash: sha(data)})
	if err != nil {
		return err
	}
	script := strings.ReplaceAll(downloadTemplate, "__OW_RELEASE_ASSET__", base64.StdEncoding.EncodeToString(metadata))
	header := strings.ReplaceAll(commandTemplate, "\n", "\r\n")
	header += "::OW_BOOTSTRAP " + base64.StdEncoding.EncodeToString([]byte(script)) + "\r\n"
	return os.WriteFile(output, []byte(header), 0644)
}
