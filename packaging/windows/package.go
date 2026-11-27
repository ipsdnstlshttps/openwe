// Command package builds a local, self-contained Windows installer.
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"debug/pe"
	_ "embed"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

//go:embed install.cmd.in
var commandTemplate string

//go:embed bootstrap.ps1
var bootstrapTemplate string

//go:embed install-elevated.ps1
var elevatedTemplate string

const windowsArch = "amd64"
const xrayHash = "1262522266337b824f07beb8e1375786b437683b3890105469088f8e17e0a69d" // Xray v26.11.9 Windows x64.

func main() {
	binary := flag.String("openwe", "", "Path to Openwe .exe")
	login := flag.String("login", "", "Path to the windowless login launcher")
	xray := flag.String("xray", "", "Path to official Windows Xray v26.11.9 ZIP")
	output := flag.String("out", "", "Output .cmd path")
	base := flag.String("release-base", "", "HTTPS release directory for the download command")
	bundle := flag.String("bundle", "", "Path to the packaged x64 installer")
	flag.Parse()
	if flag.NArg() != 0 || *output == "" {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	switch {
	case *base != "" && *bundle != "" && *binary == "" && *login == "" && *xray == "":
		err = buildDownloadCommand(*base, *bundle, *output)
	case *base == "" && *bundle == "" && *binary != "" && *login != "" && *xray != "":
		err = buildInstaller(*binary, *login, *xray, *output)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "package Windows:", err)
		os.Exit(1)
	}
	fmt.Println("Created", *output)
}

func buildInstaller(binary, login, xray, output string) error {
	artifact, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	if err := verifyPE(artifact, false); err != nil {
		return fmt.Errorf("Openwe: %w", err)
	}
	launcher, err := os.ReadFile(login)
	if err != nil {
		return err
	}
	if err := verifyPE(launcher, false); err != nil {
		return fmt.Errorf("Openwe login: %w", err)
	}
	launcherPE, err := pe.NewFile(bytes.NewReader(launcher))
	if err != nil {
		return err
	}
	header, ok := launcherPE.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		return errors.New("the login launcher must use the Windows GUI subsystem")
	}
	upstream, err := os.ReadFile(xray)
	if err != nil {
		return err
	}
	if sha(upstream) != xrayHash {
		return errors.New("the Xray release archive checksum does not match the pinned x64 build")
	}
	source, err := zip.NewReader(bytes.NewReader(upstream), int64(len(upstream)))
	if err != nil {
		return err
	}
	core, err := fsRead(source, "xray.exe")
	if err != nil {
		return err
	}
	if err := verifyPE(core, false); err != nil {
		return fmt.Errorf("Xray: %w", err)
	}
	driver, err := fsRead(source, "wintun.dll")
	if err != nil {
		return err
	}
	if err := verifyPE(driver, true); err != nil {
		return fmt.Errorf("Wintun: %w", err)
	}
	xrayLicense, err := fsRead(source, "LICENSE")
	if err != nil {
		return err
	}
	wintunLicense, err := fsRead(source, "LICENSE-Wintun")
	if err != nil {
		return err
	}
	var payload bytes.Buffer
	archive := zip.NewWriter(&payload)
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"Openwe.exe", artifact}, {"login/Openwe.exe", launcher}, {"xray.exe", core}, {"wintun.dll", driver},
		{"LICENSE-Xray.txt", xrayLicense}, {"LICENSE-Wintun.txt", wintunLicense},
	} {
		entry, err := archive.Create(file.name)
		if err != nil {
			return err
		}
		if _, err := entry.Write(file.data); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return writeInstaller(output, payload.Bytes(), sha(core))
}

func verifyPE(data []byte, dll bool) error {
	file, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if file.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || (file.Characteristics&pe.IMAGE_FILE_DLL != 0) != dll {
		return errors.New("unexpected executable type or architecture")
	}
	if dll {
		header, ok := file.OptionalHeader.(*pe.OptionalHeader64)
		if !ok || header.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY].Size == 0 {
			return errors.New("Wintun is missing an Authenticode signature")
		}
	}
	return nil
}

func fsRead(archive *zip.Reader, name string) ([]byte, error) {
	file, err := archive.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func sha(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func writeInstaller(output string, payload []byte, xrayDigest string) error {
	replace := strings.NewReplacer("__OW_CPU__", "9", "__OW_ARCH__", windowsArch,
		"__OW_SHA256__", sha(payload), "__OW_XRAY_SHA256__", xrayDigest)
	bootstrap := replace.Replace(bootstrapTemplate)
	elevated := replace.Replace(elevatedTemplate)
	// -EncodedCommand uses base64 of UTF-16LE. Leave headroom for the
	// original path and SID before the Windows process command length limit.
	if len(utf16.Encode([]rune(elevated)))*2*4/3 > 26000 {
		return errors.New("the elevated installer exceeds the safe command length")
	}
	file, err := os.CreateTemp(filepath.Dir(output), ".openwe-*.cmd")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	writer := bufio.NewWriterSize(file, 64*1024)
	base64Line := base64.StdEncoding.EncodeToString
	header := strings.ReplaceAll(commandTemplate, "\n", "\r\n") +
		"::OW_BOOTSTRAP " + base64Line([]byte(bootstrap)) + "\r\n" +
		"::OW_ARCH " + windowsArch + "\r\n" +
		"::OW_ELEVATED " + base64Line([]byte(elevated)) + "\r\n::OW_PAYLOAD\r\n"
	if _, err := writer.WriteString(header); err != nil {
		return err
	}
	encoded := base64Line(payload)
	for len(encoded) > 96 {
		if _, err := writer.WriteString(encoded[:96] + "\r\n"); err != nil {
			return err
		}
		encoded = encoded[96:]
	}
	if _, err := writer.WriteString(encoded + "\r\n"); err != nil {
		return err
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), output)
}
