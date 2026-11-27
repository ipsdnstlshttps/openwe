package windows

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"openwe/internal/core/socks5"
	"openwe/internal/core/tun"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"openwe/internal/app"
	_ "openwe/internal/branding"
	"openwe/internal/core"
	"openwe/internal/profile"
	"openwe/internal/warp"
)

const installedTestMode = "OPENWE_TEST_INSTALLED_WINDOWS"
const installedTestProfile = "OPENWE_TEST_WINDOWS_PROFILE"

func TestInstalledWindowsService(t *testing.T) {
	if os.Getenv(installedTestMode) == "" {
		t.Skip("set " + installedTestMode + " to service, warp or profile")
	}
	dir := installedDirectory(t)
	cli := filepath.Join(dir, "openwe.exe")
	alias := filepath.Join(dir, "ow.exe")
	cliFile, err := os.Stat(cli)
	if err != nil {
		t.Fatal("installed openwe.exe is missing")
	}
	aliasFile, err := os.Stat(alias)
	if err != nil || !os.SameFile(cliFile, aliasFile) {
		t.Fatal("ow.exe does not point to installed Openwe")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, alias, "--version").Output()
	if err != nil || !bytes.HasPrefix(version, []byte("Openwe ")) {
		t.Fatal("installed command did not return its version")
	}
	if err := exec.CommandContext(ctx, cli, "--windows-check-service").Run(); err != nil {
		t.Fatal("the installer's readiness check failed:", err)
	}
	client := NewServiceClient(filepath.Join(dir, "xray.exe"), "")
	info, err := client.Probe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != bundledXrayVersion || !info.XrayTUN || !info.VLESSTUN || client.Snapshot().Mode != "tun" {
		t.Fatal("the installed service did not report Windows TUN support")
	}
	t.Logf("%s, Xray %s, service state %s", bytes.TrimSpace(version), info.Version, client.Snapshot().State)
}

func TestInstalledWindowsTUN(t *testing.T) {
	mode := os.Getenv(installedTestMode)
	if mode == "" || mode == "service" {
		t.Skip("set " + installedTestMode + " to warp or profile on an isolated Windows test machine")
	}
	if mode != "warp" && mode != "profile" {
		t.Fatal("test mode must be service, warp or profile")
	}
	xray := filepath.Join(installedDirectory(t), "xray.exe")
	client := NewServiceClient(xray, filepath.Join(t.TempDir(), "routes.txt"))
	if err := client.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if client.Snapshot().State != "disconnected" || otherVPNSelected() {
		t.Fatal("the test requires an idle Openwe service and no other VPN")
	}
	if err := verifyNetworkReleased(); err != nil {
		t.Fatal(err)
	}
	before, err := captureTestNetwork()
	if err != nil {
		t.Fatal(err)
	}
	p := acceptanceProfile(t, mode, xray)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if err := client.Refresh(ctx); err != nil {
			t.Error("could not confirm final service state:", err)
			return
		}
		if snap := client.Snapshot(); snap.State != "disconnected" && snap.ProfileID == core.ProfileID(p) {
			if err := client.Stop(ctx); err != nil {
				t.Error("could not stop the test tunnel:", err)
				return
			}
		}
		if err := before.verify(); err != nil {
			t.Error(err)
		}
	})

	for _, full := range []bool{true, false} {
		label := "rules"
		if full {
			label = "full"
		}
		ok := t.Run(label, func(t *testing.T) {
			runClientAndExit(t, installedClientRequest{Profile: p, FullTunnel: full, RoutesPath: client.RoutesPath})
			if err := client.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			snapshot := client.Snapshot()
			if snapshot.State != "connected" || snapshot.ProfileID != core.ProfileID(p) || snapshot.Endpoint != adapterName {
				t.Fatal("the tunnel did not survive the controller process exiting")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			target := core.HealthURL
			if p.Type == "xray-warp" {
				target = core.WarpTraceURL
			}
			_, err := tun.CheckTUNHTTPS(ctx, target)
			cancel()
			if err != nil {
				t.Fatal("HTTPS from the ordinary user's process failed:", err)
			}
			// A configured route alone does not prove that the selected
			// outbound can complete an IPv6 connection from the user session.
			testIPv6 := p.Type == "vless"
			if p.Type == "xray-warp" {
				warp, err := p.XrayWARP()
				if err != nil {
					t.Fatal(err)
				}
				testIPv6 = warp.FullIPv6
			}
			if testIPv6 {
				ipv6, cancel := context.WithTimeout(t.Context(), 12*time.Second)
				_, err := tun.CheckTUNHTTPSIPv6(ipv6, target)
				cancel()
				if err != nil {
					t.Fatal("IPv6 HTTPS from the ordinary user's process failed:", err)
				}
			}
			if err := client.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := before.verify(); err != nil {
				t.Fatal(err)
			}
		})
		if !ok {
			return
		}
	}
	t.Run("disconnect-during-start", func(t *testing.T) {
		if err := client.StartNamed(t.Context(), p, "Windows acceptance"); err != nil {
			t.Fatal(err)
		}
		if err := client.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := before.verify(); err != nil {
			t.Fatal(err)
		}
	})
}

func installedDirectory(t *testing.T) string {
	t.Helper()
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatal("could not read the Windows installation path")
	}
	defer key.Close()
	dir, _, err := key.GetStringValue("ProgramFilesDir")
	if err != nil || !filepath.IsAbs(dir) {
		t.Fatal("could not resolve Program Files")
	}
	return filepath.Join(dir, "Openwe")
}

func acceptanceProfile(t *testing.T, mode, binary string) profile.Profile {
	t.Helper()
	if mode == "profile" {
		path := os.Getenv(installedTestProfile)
		if path == "" {
			t.Fatal("set " + installedTestProfile + " to a dedicated test profile")
		}
		p, err := profile.Load(path)
		if err != nil {
			t.Fatal("could not load the dedicated test profile")
		}
		return p
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	proxy := &socks5.Proxy{Binary: binary}
	p, err := warp.Prepare(ctx, t.TempDir(), func(ctx context.Context, p profile.Profile) error {
		_, err := proxy.TestProfile(ctx, p)
		return err
	})
	if err != nil {
		t.Fatal("could not provision a separate QA WARP profile:", err)
	}
	return p
}

type installedClientRequest struct {
	Profile    profile.Profile
	FullTunnel bool
	RoutesPath string
}

func runClientAndExit(t *testing.T, request installedClientRequest) {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	if err := writeFrame(&input, request); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), StartupWait+10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--test-installed-tun-client")
	cmd.Stdin = &input
	// The child emits only normalized controller errors, never raw Xray output.
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("controller child did not connect and exit: %v (%s)", err, bytes.TrimSpace(output))
	}
}

func runInstalledTestClient() int {
	var request installedClientRequest
	if readFrame(os.Stdin, &request) != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), StartupWait)
	defer cancel()
	client := NewServiceClient("", request.RoutesPath)
	client.SetFullWARP(request.FullTunnel)
	if err := client.Refresh(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	client.Attach(ctx)
	controller := app.New(client, &request.Profile)
	defer controller.Close()
	controller.Handle(ctx, "/connect")
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for {
		state, detail := controller.ConnectionStatus()
		if state == "connected" {
			_, quit := controller.Handle(ctx, "/exit")
			if quit {
				return 0
			}
			return 1
		}
		if state == "error" {
			_, _ = io.WriteString(os.Stderr, detail)
			return 1
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr, "timeout waiting for the controller")
			return 1
		case <-tick.C:
		}
	}
}

type testNetworkBaseline struct {
	routes map[netip.Addr]uint32
	dns    map[uint32][]string
}

func captureTestNetwork() (testNetworkBaseline, error) {
	baseline := testNetworkBaseline{routes: make(map[netip.Addr]uint32), dns: make(map[uint32][]string)}
	for _, target := range publicTargets {
		index, err := bestInterface(target)
		if err != nil || index == 0 {
			continue
		}
		baseline.routes[target] = index
		if _, recorded := baseline.dns[index]; recorded {
			continue
		}
		dns, err := testPhysicalDNS(index)
		if err != nil {
			return baseline, err
		}
		baseline.dns[index] = dns
	}
	if len(baseline.routes) == 0 {
		return baseline, errors.New("no public route available before test")
	}
	return baseline, nil
}

func (baseline testNetworkBaseline) verify() error {
	if err := verifyNetworkReleased(); err != nil {
		return err
	}
	for target, original := range baseline.routes {
		if index, err := bestInterface(target); err != nil || index != original {
			return errors.New("the physical route changed during the test")
		}
	}
	for index, original := range baseline.dns {
		dns, err := testPhysicalDNS(index)
		if err != nil {
			return err
		}
		if !slices.Equal(dns, original) {
			return errors.New("the physical interface DNS settings changed during the test")
		}
	}
	return nil
}

func testPhysicalDNS(index uint32) ([]string, error) {
	adapter, err := findAdapter(func(candidate *win.IpAdapterAddresses) bool {
		return candidate.IfIndex == index || candidate.Ipv6IfIndex == index
	})
	if err != nil || adapter == nil {
		return nil, errors.New("could not check the physical interface DNS servers")
	}
	return adapterDNS(adapter), nil
}
