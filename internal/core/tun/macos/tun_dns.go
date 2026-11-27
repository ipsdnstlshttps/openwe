//go:build darwin

package macos

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
)

const tunnelDNS = "198.18.8.2"
const dnsRecoveryPath = "/private/var/db/etherquic/dns-recovery.json"

type dnsService struct {
	Name    string
	Servers []string
}
type dnsJournal struct {
	PID      int
	BootID   string
	Services []dnsService
	Applied  []string
}
type dnsCommand func(context.Context, ...string) (string, error)

func networkDNSCommand(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/networksetup", args...).Output()
	if err != nil {
		return "", errors.New("команда настройки DNS не выполнена")
	}
	return string(data), nil
}

// Ignore VPN services and disabled services; preserve names containing spaces.
func physicalDNSServices(output string) []string {
	var names []string
	name := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "(") && !strings.HasPrefix(line, "(Hardware Port:") {
			name = ""
			if end := strings.Index(line, ") "); end > 0 && !strings.Contains(line[:end], "*") {
				name = line[end+2:]
				if strings.HasPrefix(name, "*") {
					name = ""
				}
			}
			continue
		}
		if name != "" && strings.HasPrefix(line, "(Hardware Port:") {
			if i := strings.LastIndex(line, "Device: "); i >= 0 {
				device := strings.TrimSuffix(line[i+8:], ")")
				if strings.HasPrefix(device, "en") || strings.HasPrefix(device, "bridge") || strings.HasPrefix(device, "bond") {
					names = append(names, name)
				}
			}
			name = ""
		}
	}
	return names
}
func readDNS(ctx context.Context, run dnsCommand, name string) ([]string, error) {
	output, err := run(ctx, "-getdnsservers", name)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(output)
	if strings.HasPrefix(text, "There aren't any DNS Servers set on ") {
		return nil, nil
	}
	var result []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if net.ParseIP(line) == nil {
			return nil, errors.New("не удалось прочитать исходные DNS")
		}
		result = append(result, line)
	}
	if len(result) == 0 {
		return nil, errors.New("пустой ответ о настройках DNS")
	}
	return result, nil
}
func setDNS(ctx context.Context, run dnsCommand, name string, servers []string) error {
	args := []string{"-setdnsservers", name}
	if len(servers) == 0 {
		args = append(args, "Empty")
	} else {
		args = append(args, servers...)
	}
	if _, err := run(ctx, args...); err != nil {
		return err
	}
	actual, err := readDNS(ctx, run, name)
	if err != nil || !reflect.DeepEqual(actual, servers) {
		return errors.New("macOS не подтвердила изменение DNS")
	}
	return nil
}
func restoreDNS(ctx context.Context, run dnsCommand, services []dnsService, applied []string) error {
	if len(applied) == 0 {
		applied = []string{tunnelDNS}
	}
	var failed bool
	for _, service := range services {
		current, err := readDNS(ctx, run, service.Name)
		if err != nil {
			failed = true
			continue
		}
		// Preserve settings changed explicitly by another application/user.
		if !reflect.DeepEqual(current, applied) {
			continue
		}
		if setDNS(ctx, run, service.Name, service.Servers) != nil {
			failed = true
		}
	}
	if failed {
		return errors.New("не удалось восстановить прежние DNS; запись восстановления сохранена")
	}
	return nil
}

// A root-owned journal enables recovery after SIGKILL or power loss. Never
// overwrite a live worker's DNS settings, or discard failed recovery records.
func startTUNDNS(ctx context.Context, run dnsCommand, path string, servers ...string) (func() error, error) {
	if len(servers) == 0 {
		servers = []string{tunnelDNS}
	}
	if data, err := os.ReadFile(path); err == nil {
		var old dnsJournal
		if json.Unmarshal(data, &old) != nil || old.PID <= 0 {
			return nil, errors.New("повреждена запись восстановления DNS")
		}
		err := syscall.Kill(old.PID, 0)
		currentBoot := dnsBootID()
		sameBoot := old.BootID == "" || currentBoot == "" || old.BootID == currentBoot
		if sameBoot && (err == nil || err == syscall.EPERM) {
			return nil, errors.New("DNS уже управляется другим процессом Openwe")
		}
		if err := restoreDNS(ctx, run, old.Services, old.Applied); err != nil {
			return nil, err
		}
		if os.Remove(path) != nil {
			return nil, errors.New("не удалось завершить восстановление DNS")
		}
	} else if !os.IsNotExist(err) {
		return nil, errors.New("не удалось прочитать запись восстановления DNS")
	}
	output, err := run(ctx, "-listnetworkserviceorder")
	if err != nil {
		return nil, err
	}
	names := physicalDNSServices(output)
	if len(names) == 0 {
		return nil, errors.New("не найдены физические сетевые службы для DNS")
	}
	journal := dnsJournal{PID: os.Getpid(), BootID: dnsBootID(), Applied: servers}
	for _, name := range names {
		servers, err := readDNS(ctx, run, name)
		if err != nil {
			return nil, err
		}
		journal.Services = append(journal.Services, dnsService{name, servers})
	}
	data, _ := json.Marshal(journal)
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return nil, errors.New("не удалось подготовить каталог восстановления DNS")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, errors.New("не удалось сохранить исходные DNS")
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return nil, errors.New("не удалось сохранить исходные DNS")
	}
	restore := func() error {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := restoreDNS(restoreCtx, run, journal.Services, journal.Applied); err != nil {
			return err
		}
		if os.Remove(path) != nil {
			return errors.New("не удалось удалить запись восстановления DNS")
		}
		return nil
	}
	for _, service := range journal.Services {
		if err := setDNS(ctx, run, service.Name, servers); err != nil {
			if restoreErr := restore(); restoreErr != nil {
				return nil, restoreErr
			}
			return nil, err
		}
	}
	return restore, nil
}

var errDNSReplaced = errors.New("системный DNS заменён внешним резолвером")

func checkDNSOutput(output string, servers ...string) error {
	if len(servers) == 0 {
		servers = []string{tunnelDNS}
	}
	allowed := make(map[netip.Addr]bool, len(servers))
	for _, server := range servers {
		addr, _ := netip.ParseAddr(server)
		allowed[addr] = true
	}
	found := false
	// scutil lists the default resolver first, then supplemental and scoped
	// resolvers. Their presence alone does not replace the default resolver.
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && ((fields[0] == "resolver" && fields[1] != "#1") ||
			strings.HasPrefix(strings.TrimSpace(line), "DNS configuration (")) {
			break
		}
		if len(fields) >= 3 && strings.HasPrefix(fields[0], "nameserver[") {
			found = true
			addr, err := netip.ParseAddr(fields[2])
			if err != nil || !allowed[addr] {
				return errDNSReplaced
			}
		}
	}
	if !found {
		return errors.New("системный DNS Openwe ещё не установлен")
	}
	return nil
}
func checkSystemDNS(ctx context.Context, servers ...string) error {
	data, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output()
	if err != nil {
		return errors.New("не удалось проверить системный DNS")
	}
	return checkDNSOutput(string(data), servers...)
}

func dnsBootID() string {
	data, err := exec.Command("/usr/sbin/sysctl", "-n", "kern.boottime").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func recoverTUNDNS(ctx context.Context) error {
	data, err := os.ReadFile(dnsRecoveryPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var j dnsJournal
	if json.Unmarshal(data, &j) != nil || j.PID <= 0 {
		return errors.New("повреждена запись восстановления DNS")
	}
	current := dnsBootID()
	sameBoot := j.BootID == "" || current == "" || j.BootID == current
	if err := syscall.Kill(j.PID, 0); sameBoot && (err == nil || err == syscall.EPERM) {
		return errors.New("DNS принадлежит работающему worker")
	}
	if err := restoreDNS(ctx, networkDNSCommand, j.Services, j.Applied); err != nil {
		return err
	}
	return os.Remove(dnsRecoveryPath)
}
