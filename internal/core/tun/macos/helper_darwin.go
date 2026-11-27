//go:build darwin

package macos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"openwe/internal/core"
	"openwe/internal/core/tun"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"openwe/internal/profile"
)

const helperDir = "/Library/PrivilegedHelperTools/com.egg.network"
const helperExecutable = helperDir + "/egg-helper"
const helperSocket = "/private/var/run/com.egg.network/control.sock"
const helperLabel = "com.egg.network"
const helperPlist = "/Library/LaunchDaemons/com.egg.network.plist"
const helperProtocol = 2
const maxHelperRequest = 128 * 1024

type helperRequest struct {
	Version        int              `json:"version"`
	Operation      string           `json:"operation"`
	Profile        *profile.Profile `json:"profile,omitempty"`
	KillSwitch     bool             `json:"killswitch,omitempty"` // Accepted for older clients; the old filter is never enabled.
	ProfileName    string           `json:"profile_name,omitempty"`
	TransportIP    string           `json:"transport_ip,omitempty"`
	FailFast       bool             `json:"fail_fast,omitempty"`
	ResumeAfterVPN bool             `json:"resume_after_vpn,omitempty"`
}

func peerUID(c *net.UnixConn) (uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		cred, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		peerErr = e
		if e == nil {
			uid = cred.Uid
		}
	})
	if err != nil {
		return 0, err
	}
	return uid, peerErr
}

func writeHelperRequest(w io.Writer, request helperRequest) error {
	request.Version = helperProtocol
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if len(data) > maxHelperRequest {
		return errors.New("profile too large")
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
func readHelperRequest(r io.Reader) (helperRequest, error) {
	var req helperRequest
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return req, err
	}
	if n == 0 || n > maxHelperRequest {
		return req, errors.New("invalid request size")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return req, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return req, err
	}
	if req.Version != helperProtocol {
		return req, errors.New("protocol mismatch")
	}
	switch req.Operation {
	case "ping", "release", "status", "disconnect", "resume-vpn", "hold-install":
		if req.Profile != nil {
			return req, errors.New("unexpected profile")
		}
	case "connect":
		if req.Profile == nil {
			return req, errors.New("missing profile")
		}
		if req.ProfileName != profile.SafeName(req.ProfileName) {
			return req, errors.New("invalid profile name")
		}
		if err := req.Profile.Validate(); err != nil {
			return req, err
		}
	default:
		return req, errors.New("unknown operation")
	}
	return req, nil
}
func connectHelper(ctx context.Context, req helperRequest) (net.Conn, error) {
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", helperSocket)
	if err != nil {
		return nil, errors.New("служебный компонент недоступен; выполните ow --install-helper")
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		return nil, errors.New("неверный канал помощника")
	}
	uid, err := peerUID(u)
	if err != nil || uid != 0 {
		c.Close()
		return nil, errors.New("не подтверждены права служебного компонента")
	}
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err = writeHelperRequest(c, req)
	c.SetWriteDeadline(time.Time{})
	if err != nil {
		c.Close()
		return nil, errors.New("не удалось передать запрос помощнику")
	}
	return c, nil
}

// The daemon alone launches this session worker over an inherited root socket.
func RunHelperWorker(uid int) int {
	if os.Geteuid() != 0 || uid != 0 {
		return 2
	}
	f := os.NewFile(3, "helper-client")
	c, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return 1
	}
	defer c.Close()
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 1
	}
	owner, err := peerUID(u)
	if err != nil || int(owner) != uid {
		return 1
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	req, err := readHelperRequest(c)
	c.SetReadDeadline(time.Time{})
	if err != nil {
		return 1
	}
	if req.Operation != "connect" {
		return 2
	}
	lock, err := os.OpenFile(helperDir+"/session.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 1
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		io.WriteString(c, "egg-worker: session-busy\n")
		return 1
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	routeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	var peer netip.Addr
	if req.Profile.Type == "vless" {
		peer, err = netip.ParseAddr(req.TransportIP)
		if err != nil || peer.Zone() != "" || peer.IsUnspecified() || peer.IsLoopback() || peer.IsMulticast() {
			cancel()
			return 1
		}
	} else {
		warp, err := req.Profile.XrayWARP()
		if err != nil {
			cancel()
			return 1
		}
		peer = warp.Remote.Addr()
	}
	transport, err := transportForAddress(routeCtx, peer, lookupRoute)
	cancel()
	if err != nil {
		io.WriteString(c, "egg-worker: xray-egress-route\n")
		return 1
	}
	iface := transport.iface
	nativeIPv6 := req.Profile.Routes != nil && publicIPv6OnUplink(iface)
	ipv6 := tun.PlanIPv6(*req.Profile, nativeIPv6, true)
	data, err := buildXrayTUNConfigWithPeer(*req.Profile, iface, nativeIPv6, peer)
	if err != nil {
		return 1
	}
	core, err := os.ReadFile(helperDir + "/xray")
	if err != nil || !trustedXrayBinary(core) {
		return 1
	}
	result := runXrayTUNSession(c, data, core, ipv6.Capture)
	if result == 0 {
		io.WriteString(c, "egg-worker: session-clean\n")
	}
	return result
}

func RunHelper(uid int) int {
	if os.Geteuid() != 0 || uid < 501 {
		return 2
	}
	dir := filepath.Dir(helperSocket)
	if os.MkdirAll(dir, 0755) != nil {
		return 1
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0755 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return 1
	}
	os.Remove(helperSocket)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: helperSocket, Net: "unix"})
	if err != nil {
		return 1
	}
	defer l.Close()
	if os.Chown(helperSocket, uid, -1) != nil || os.Chmod(helperSocket, 0600) != nil {
		return 1
	}
	service := newBackgroundService(&TUN{Binary: helperDir + "/xray", sessionLauncher: launchOwnedSession, releaseNetwork: recoverServiceNetwork})
	service.info.ManagedInstaller = true
	service.info.Recovery = true
	boot, _ := unix.Sysctl("kern.bootsessionuuid")
	service.journal = tun.IntentJournal{Path: filepath.Join(dir, "connection-intent.json"), Boot: boot, Owner: fmt.Sprint(uid)}
	if intent, ok := service.journal.Load(); ok && service.info.XrayTUN {
		service.mu.Lock()
		service.recovering = true
		service.retryStart = true
		service.intent = intent
		service.resumeAfterVPN = intent.ResumeAfterVPN
		service.name, service.id = intent.Name, core.ProfileID(intent.Profile)
		watch, cancel := context.WithCancel(context.Background())
		service.resumeWatch = cancel
		go service.watchVPNResume(watch, service.resumeGeneration, intent.Profile, intent.Name)
		service.mu.Unlock()
	}
	service.info.VLESSTUN = service.info.XrayTUN
	slots := make(chan struct{}, 8)
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return 1
		}
		peer, e := peerUID(c)
		if e != nil || int(peer) != uid {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			defer func() { c.Close(); <-slots }()
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			req, err := readHelperRequest(c)
			if err != nil || req.TransportIP != "" {
				return
			}
			c.SetReadDeadline(time.Time{})
			c.SetWriteDeadline(time.Now().Add(60 * time.Second))
			if req.Operation == "ping" {
				io.WriteString(c, "egg-helper-v2\n")
				return
			}
			writeHelperReply(c, service.handle(req))
		}()
	}

}

// CheckHelperBuild compares the executable used by this invocation with the
// root-owned installed copy. It does not send requests or touch the network.
func CheckHelperBuild() error {
	exe, err := os.Executable()
	if err != nil {
		return errors.New("не удалось определить путь к текущему Openwe")
	}
	app, err := os.ReadFile(exe)
	if err != nil {
		return errors.New("не удалось прочитать текущий Openwe")
	}
	return checkInstalledHelper(app)
}

func checkInstalledHelper(app []byte) error {
	installed, err := os.ReadFile(helperExecutable)
	if err != nil {
		return errors.New("не удалось прочитать установленный помощник")
	}
	if !bytes.Equal(installed, app) {
		return errors.New("установленный помощник отличается от текущей сборки Openwe; выполните ow --install-helper")
	}
	return nil
}

// UpdateHelperOnStartup updates an existing, idle helper from the local build.
// A failed or cancelled update leaves the caller free to open the interface.
func UpdateHelperOnStartup(ctx context.Context, corePath string) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	file, err := os.Open(exe)
	if err != nil {
		return false, err
	}
	defer file.Close()
	// Serialise simultaneous interactive launches of the same build.
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, nil
		}
		return false, err
	}
	installed, err := os.ReadFile(helperExecutable)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("не удалось прочитать установленный помощник")
	}
	app, err := io.ReadAll(file)
	if err != nil {
		return false, err
	}
	if bytes.Equal(installed, app) {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	service := &ServiceTUN{}
	reply, err := service.request(checkCtx, helperRequest{Operation: "status"})
	if err != nil {
		return false, errors.New("автообновление отложено: помощник не подтвердил состояние VPN")
	}
	if !helperIdleForUpdate(reply.Snapshot) {
		return false, errors.New("обновление помощника отложено до следующего запуска без активной сессии")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := InstallHelper(corePath); err != nil {
		return false, err
	}
	return true, nil
}

func helperIdleForUpdate(snapshot core.Snapshot) bool {
	return (snapshot.State == "disconnected" || snapshot.State == "error") && snapshot.Endpoint == "" && !snapshot.KillSwitchActive
}

// InstallHelper stages user-readable binaries before native elevation. The
// installed copy and core are root-owned, never executed from Documents.
func InstallHelper(corePath string) error {
	// Avoid an authorization prompt when updating would interrupt a live VPN.
	if exec.Command("/usr/bin/pgrep", "-f", "^"+helperExecutable+" --helper-worker").Run() == nil {
		return errors.New("сначала выполните /disconnect в работающем Openwe, затем повторите ow --install-helper")
	}
	if os.Getuid() < 501 {
		return errors.New("устанавливай помощник от обычного пользователя")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	app, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	core, err := os.ReadFile(corePath)
	if err != nil || !trustedXrayBinary(core) {
		return errors.New("целостность Xray не совпала с проверенной сборкой 26.11.9 для arm64")
	}
	dir, err := os.MkdirTemp("/private/tmp", "egg-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, data := range map[string][]byte{"egg-helper": app, "xray": core} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			return err
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>com.egg.network</string><key>ProgramArguments</key><array><string>%s</string><string>--helper-daemon</string><string>%d</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ThrottleInterval</key><integer>5</integer><key>ExitTimeOut</key><integer>60</integer></dict></plist>`, helperExecutable, os.Getuid())
	if err := os.WriteFile(filepath.Join(dir, "helper.plist"), []byte(plist), 0600); err != nil {
		return err
	}
	installer := helperInstallScript(dir, os.Getuid(), app, core, []byte(plist))
	cmd := exec.Command("/usr/bin/osascript", "-e", "on run argv\n do shell script (item 1 of argv) with administrator privileges\nend run", installer)
	if cmd.Run() != nil {
		return errors.New("установка помощника не завершена; проверьте разрешение macOS и состояние Openwe")
	}
	return checkInstalledHelper(app)
}

func CheckHelperForInstall(hold bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	service := &ServiceTUN{}
	reply, err := service.request(ctx, helperRequest{Operation: "status"})
	if err != nil || !reply.Info.XrayTUN || !helperIdleForUpdate(reply.Snapshot) {
		return errors.New("системный помощник не подтвердил готовность к обновлению")
	}
	if hold && reply.Info.ManagedInstaller {
		_, err = service.request(ctx, helperRequest{Operation: "hold-install"})
	}
	return err
}

func helperInstallScript(source string, uid int, app, xray, plist []byte) string {
	return fmt.Sprintf(`set -eu
umask 077
uid_arg=%q
source=%s
bundle=%s
plist=%s
job=%s
lock="$bundle.install-lock"
/bin/mkdir -m 711 "$lock"
changing=no
committed=no
had_service=no
finish() {
  result=$?
  restored=yes
  trap - EXIT HUP INT TERM
  if [ "$changing" = yes ] && [ "$committed" = no ]; then
    set +e
    /bin/launchctl bootout "$job" 2>/dev/null
    for name in egg-helper xray; do
      if [ -f "$lock/old-$name" ]; then
        /bin/mv -f "$lock/old-$name" "$bundle/$name" || restored=no
      else
        /bin/rm -f "$bundle/$name" || restored=no
      fi
    done
    if [ -f "$lock/old.plist" ]; then
      /bin/mv -f "$lock/old.plist" "$plist" || restored=no
    else
      /bin/rm -f "$plist" || restored=no
    fi
    if [ "$had_service" = yes ]; then
      /bin/launchctl bootstrap system "$plist" || restored=no
    fi
  fi
  if [ "$restored" = yes ]; then
    /bin/rm -rf "$lock"
  else
    printf '%%s\n' 'Rollback did not finish. Helper backup was preserved.' >&2
  fi
  exit "$result"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM
/usr/bin/install -o root -g wheel -m 755 "$source/egg-helper" "$lock/egg-helper"
/usr/bin/install -o root -g wheel -m 700 "$source/xray" "$lock/xray"
/usr/bin/install -o root -g wheel -m 644 "$source/helper.plist" "$lock/helper.plist"
hash_check() {
  actual=$(/usr/bin/shasum -a 256 < "$lock/$1")
  [ "${actual%%%% *}" = "$2" ]
}
hash_check egg-helper %x
hash_check xray %x
hash_check helper.plist %x

if /bin/launchctl print "$job" >/dev/null 2>&1; then
  had_service=yes
  /usr/bin/sudo -n -u "$uid_arg" "$lock/egg-helper" --hold-helper-for-install
fi
if /usr/bin/pgrep -f '^%s --helper-worker' >/dev/null; then exit 20; fi
/usr/bin/install -d -o root -g wheel -m 755 "$bundle"
for name in egg-helper xray; do
  if [ -f "$bundle/$name" ]; then /bin/cp -p "$bundle/$name" "$lock/old-$name"; fi
done
if [ -f "$plist" ]; then /bin/cp -p "$plist" "$lock/old.plist"; fi
if [ "$had_service" = yes ]; then /bin/launchctl bootout "$job"; fi
changing=yes
/bin/mv -f "$lock/egg-helper" "$bundle/egg-helper"
/bin/mv -f "$lock/xray" "$bundle/xray"
/bin/mv -f "$lock/helper.plist" "$plist"
/bin/launchctl bootstrap system "$plist"
attempt=0
while [ "$attempt" -lt 10 ]; do
  if /usr/bin/sudo -n -u "$uid_arg" "$bundle/egg-helper" --verify-installed-helper; then
    committed=yes
    exit 0
  fi
  attempt=$((attempt + 1))
  /bin/sleep 1
done
exit 1
`, "#"+fmt.Sprint(uid), shellQuote(source), helperDir, helperPlist, "system/"+helperLabel,
		sha256.Sum256(app), sha256.Sum256(xray), sha256.Sum256(plist), helperExecutable)
}

func UninstallHelper() error {
	script := "set -eu\nif /usr/bin/pgrep -f '^" + helperExecutable + " --helper-worker' >/dev/null; then exit 20; fi\n" +
		helperExecutable + " --network-release\n/bin/launchctl bootout system/" + helperLabel + "\n/bin/rm -f " + helperPlist + "\n/bin/rm -rf " + helperDir + " /private/var/run/com.egg.network"
	if exec.Command("/usr/bin/osascript", "-e", "on run argv\n do shell script (item 1 of argv) with administrator privileges\nend run", script).Run() != nil {
		return errors.New("не удалось удалить помощник; сначала отключите Openwe и разрешите действие macOS")
	}
	return nil
}
