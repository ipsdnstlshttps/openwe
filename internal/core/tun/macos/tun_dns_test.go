//go:build darwin

package macos

import (
	"context"
	"encoding/json"
	"errors"
	"openwe/internal/core/tun"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const serviceOrderFixture = `(1) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)
(2) USB Ethernet
(Hardware Port: USB Ethernet, Device: en5)
(3) Happ
(Hardware Port: su.ffg.happ, Device: )
(*) Disabled Ethernet
(Hardware Port: USB Ethernet, Device: en6)
`

type fakeDNS struct {
	settings    map[string][]string
	failService string
	changed     int
}

func (f *fakeDNS) run(ctx context.Context, args ...string) (string, error) {
	switch args[0] {
	case "-listnetworkserviceorder":
		return serviceOrderFixture, nil
	case "-getdnsservers":
		values := f.settings[args[1]]
		if len(values) == 0 {
			return "There aren't any DNS Servers set on " + args[1] + ".", nil
		}
		return strings.Join(values, "\n"), nil
	case "-setdnsservers":
		if args[1] == f.failService && args[2] != "Empty" {
			f.failService = ""
			return "", errors.New("synthetic failure")
		}
		f.changed++
		if args[2] == "Empty" {
			f.settings[args[1]] = nil
		} else {
			f.settings[args[1]] = append([]string(nil), args[2:]...)
		}
		return "", nil
	}
	return "", errors.New("unexpected command")
}
func newFakeDNS() *fakeDNS {
	return &fakeDNS{settings: map[string][]string{"Wi-Fi": nil, "USB Ethernet": {"9.9.9.9", "149.112.112.112"}}}
}
func TestDNSSetupRestoresDHCPAndCustomServers(t *testing.T) {
	f := newFakeDNS()
	path := filepath.Join(t.TempDir(), "recovery.json")
	restore, err := startTUNDNS(context.Background(), f.run, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Wi-Fi", "USB Ethernet"} {
		if !reflect.DeepEqual(f.settings[name], []string{tunnelDNS}) {
			t.Fatal("DNS not changed")
		}
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("journal permissions")
	}
	if _, err = startTUNDNS(context.Background(), f.run, path); err == nil {
		t.Fatal("second worker accepted")
	}
	if err = restore(); err != nil {
		t.Fatal(err)
	}
	if f.settings["Wi-Fi"] != nil || !reflect.DeepEqual(f.settings["USB Ethernet"], []string{"9.9.9.9", "149.112.112.112"}) {
		t.Fatal("original settings lost")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("journal not removed")
	}
}
func TestDNSPartialFailureRollsBack(t *testing.T) {
	f := newFakeDNS()
	f.failService = "USB Ethernet"
	path := filepath.Join(t.TempDir(), "recovery.json")
	if _, err := startTUNDNS(context.Background(), f.run, path); err == nil {
		t.Fatal("failure accepted")
	}
	if f.settings["Wi-Fi"] != nil {
		t.Fatal("DHCP not restored after partial failure")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("rollback journal not removed")
	}
}
func TestDNSRecoveryPreservesExternalChanges(t *testing.T) {
	f := newFakeDNS()
	path := filepath.Join(t.TempDir(), "recovery.json")
	restore, err := startTUNDNS(context.Background(), f.run, path)
	if err != nil {
		t.Fatal(err)
	}
	f.settings["Wi-Fi"] = []string{"8.8.8.8"}
	if err = restore(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.settings["Wi-Fi"], []string{"8.8.8.8"}) {
		t.Fatal("external change overwritten")
	}
}
func TestDNSRecoversDeadWorker(t *testing.T) {
	f := newFakeDNS()
	path := filepath.Join(t.TempDir(), "recovery.json")
	f.settings["Wi-Fi"] = []string{tunnelDNS}
	data, _ := json.Marshal(dnsJournal{PID: 2147483647, Services: []dnsService{{Name: "Wi-Fi", Servers: []string{"8.8.4.4"}}}})
	os.WriteFile(path, data, 0600)
	restore, err := startTUNDNS(context.Background(), f.run, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = restore(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.settings["Wi-Fi"], []string{"8.8.4.4"}) {
		t.Fatal("dead worker settings lost")
	}
}
func TestEffectiveDNSRejectsFallback(t *testing.T) {
	if checkDNSOutput("resolver #1\n nameserver[0] : "+tunnelDNS+"\n") != nil {
		t.Fatal("tunnel DNS rejected")
	}
	for _, out := range []string{"resolver #1\n", "nameserver[0] : 192.168.1.1\n", "nameserver[0] : " + tunnelDNS + "\nnameserver[0] : 8.8.8.8\n"} {
		if checkDNSOutput(out) == nil {
			t.Fatal("external DNS accepted")
		}
	}
}
func TestEffectiveDNSChecksDefaultResolver(t *testing.T) {
	supplemental := "resolver #2\n domain : corp.test\n nameserver[0] : 192.0.2.53\n"
	scoped := "DNS configuration (for scoped queries)\nresolver #1\n nameserver[0] : 192.0.2.54\n"
	if err := checkDNSOutput("DNS configuration\nresolver #1\n nameserver[0] : " + tunnelDNS + "\n" + supplemental + scoped); err != nil {
		t.Fatal(err)
	}
	if checkDNSOutput(scoped) == nil {
		t.Fatal("scoped resolver accepted without a default")
	}
}

func TestDNSServiceParsing(t *testing.T) {
	if got := physicalDNSServices(serviceOrderFixture); !reflect.DeepEqual(got, []string{"Wi-Fi", "USB Ethernet"}) {
		t.Fatal(got)
	}
}

func TestDNSRestoreFailureKeepsRecoveryRecord(t *testing.T) {
	f := newFakeDNS()
	path := filepath.Join(t.TempDir(), "recovery.json")
	restore, err := startTUNDNS(context.Background(), f.run, path)
	if err != nil {
		t.Fatal(err)
	}
	f.failService = "USB Ethernet"
	if err = restore(); err == nil {
		t.Fatal("restoration failure ignored")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("failed restoration lost recovery record")
	}
}

func TestDNSRecoveryAfterRebootIgnoresReusedPID(t *testing.T) {
	f := newFakeDNS()
	path := filepath.Join(t.TempDir(), "recovery.json")
	f.settings["Wi-Fi"] = []string{tunnelDNS}
	data, _ := json.Marshal(dnsJournal{PID: os.Getpid(), BootID: "different-boot", Services: []dnsService{{Name: "Wi-Fi", Servers: nil}}})
	os.WriteFile(path, data, 0600)
	restore, err := startTUNDNS(context.Background(), f.run, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = restore(); err != nil {
		t.Fatal(err)
	}
	if f.settings["Wi-Fi"] != nil {
		t.Fatal("DHCP not recovered after boot")
	}
}

func TestRestoreXrayDNSPreservesExternalChanges(t *testing.T) {
	f := newFakeDNS()
	f.settings["Wi-Fi"] = append([]string(nil), tun.TunnelDNS...)
	f.settings["USB Ethernet"] = []string{"192.0.2.53"}
	services := []dnsService{{Name: "Wi-Fi"}, {Name: "USB Ethernet"}}
	if err := restoreDNS(context.Background(), f.run, services, tun.TunnelDNS); err != nil {
		t.Fatal(err)
	}
	if f.settings["Wi-Fi"] != nil || !reflect.DeepEqual(f.settings["USB Ethernet"], []string{"192.0.2.53"}) {
		t.Fatal("Xray DNS was not restored or externally changed DNS was overwritten")
	}
}
