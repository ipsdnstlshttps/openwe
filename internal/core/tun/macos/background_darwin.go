//go:build darwin

package macos

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"openwe/internal/core"
	"openwe/internal/core/socks5"
	"openwe/internal/core/xray"
	"os"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"openwe/internal/profile"
)

type helperReply struct {
	Version  int
	Snapshot core.Snapshot
	Info     core.Info
	Error    string
	Logs     []core.ServiceEvent
}

func writeHelperReply(w io.Writer, r helperReply) error {
	r.Version = helperProtocol
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
func readHelperReply(r io.Reader) (helperReply, error) {
	var reply helperReply
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return reply, err
	}
	if n == 0 || n > 64*1024 {
		return reply, errors.New("invalid reply size")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return reply, err
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return reply, err
	}
	if reply.Version != helperProtocol {
		return reply, errors.New("protocol mismatch")
	}
	return reply, nil
}
func (s *backgroundService) handle(req helperRequest) helperReply {
	var err error
	switch req.Operation {
	case "status":
	case "hold-install":
		s.mu.Lock()
		if !helperIdleForUpdate(s.snapshotLocked()) {
			err = errors.New("сначала отключите Openwe или отмените ожидание")
		} else {
			s.installHold = time.Now().Add(30 * time.Second)
		}
		s.mu.Unlock()
	case "connect":
		err = s.connect(*req.Profile, req.ProfileName, req.ResumeAfterVPN, req.FailFast)
	case "resume-vpn":
		err = s.setResumeAfterVPN(req.ResumeAfterVPN)
	case "disconnect", "release":
		err = s.stop()
	default:
		err = errors.New("неизвестная операция")
	}
	s.mu.Lock()
	reply := helperReply{Snapshot: s.snapshotLocked(), Info: s.info, Logs: append([]core.ServiceEvent(nil), s.events...)}
	s.mu.Unlock()
	if err != nil {
		reply.Error = err.Error()
	}
	return reply
}

type ownedSessionConn struct {
	net.Conn
	done <-chan struct{}
}

func (c *ownedSessionConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	if e != nil {
		<-c.done
	}
	return n, e
}
func (c *ownedSessionConn) CloseWrite() error {
	return c.Conn.(*net.UnixConn).CloseWrite()
}

func launchOwnedSession(ctx context.Context, p profile.Profile, peer netip.Addr) (net.Conn, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	parent := os.NewFile(uintptr(fds[0]), "session-owner")
	child := os.NewFile(uintptr(fds[1]), "session-worker")
	conn, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return nil, err
	}
	cmd := exec.Command(helperExecutable, "--helper-worker", "0")
	cmd.ExtraFiles = []*os.File{child}
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/var/root"}
	if err = cmd.Start(); err != nil {
		child.Close()
		conn.Close()
		return nil, err
	}
	child.Close()
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	request := helperRequest{Operation: "connect", Profile: &p}
	if p.Type == "vless" {
		request.TransportIP = peer.String()
	}
	err = writeHelperRequest(conn, request)
	conn.SetWriteDeadline(time.Time{})
	if err != nil {
		conn.Close()
		<-done
		return nil, err
	}
	return &ownedSessionConn{Conn: conn, done: done}, nil
}
func recoverServiceNetwork(ctx context.Context) error {
	return releaseSystemNetwork(ctx)
}

// ServiceTUN is a UI client, never an owner of the tunnel lifetime.
type ServiceTUN struct {
	RoutesPath     string
	fullWARP       bool
	resumeAfterVPN bool
	Binary         string
	mu             sync.Mutex
	rpcMu          sync.Mutex
	logs           []core.ServiceEvent
	state          core.Snapshot
	stop           chan struct{}
	once           sync.Once
	done           chan struct{}
	rpc            func(context.Context, helperRequest) (helperReply, error)
}

func (s *ServiceTUN) request(ctx context.Context, req helperRequest) (helperReply, error) {
	s.rpcMu.Lock()
	defer s.rpcMu.Unlock()
	return s.requestLocked(ctx, req)
}

func (s *ServiceTUN) requestLocked(ctx context.Context, req helperRequest) (helperReply, error) {
	if s.rpc != nil {
		r, e := s.rpc(ctx, req)
		if e != nil {
			return r, e
		}
		return s.applyReply(r)
	}
	c, err := connectHelper(ctx, req)
	if err != nil {
		return helperReply{}, err
	}
	defer c.Close()
	deadline := time.Now().Add(60 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			c.Close()
		case <-done:
		}
	}()
	reply, err := readHelperReply(c)
	if err != nil {
		return reply, errors.New("помощник не ответил; обновите его командой ow --install-helper")
	}
	return s.applyReply(reply)
}
func (s *ServiceTUN) applyReply(reply helperReply) (helperReply, error) {
	s.mu.Lock()
	s.state = reply.Snapshot
	s.logs = append([]core.ServiceEvent(nil), reply.Logs...)
	s.mu.Unlock()
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}
func (s *ServiceTUN) Refresh(ctx context.Context) error {
	s.rpcMu.Lock()
	defer s.rpcMu.Unlock()
	return s.refreshLocked(ctx)
}

func (s *ServiceTUN) refreshLocked(ctx context.Context) error {
	_, err := s.requestLocked(ctx, helperRequest{Operation: "status"})
	if err != nil {
		s.mu.Lock()
		s.state.State = "error"
		s.state.Mode = "tun"
		s.state.Error = err.Error()
		s.mu.Unlock()
	}
	return err
}
func (s *ServiceTUN) Attach(ctx context.Context) {
	s.Refresh(ctx)
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-tick.C:
			}
			// A status check queued behind connect or disconnect can expire
			// before it reaches the helper and overwrite a valid snapshot.
			if !s.rpcMu.TryLock() {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			s.refreshLocked(ctx)
			cancel()
			s.rpcMu.Unlock()
		}
	}()
}
func (s *ServiceTUN) Detach() {
	s.once.Do(func() {
		if s.stop != nil {
			close(s.stop)
			<-s.done
		}
	})
}
func (s *ServiceTUN) Snapshot() core.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.state
	r.Mode = "tun"
	if r.State == "" {
		r.State = "disconnected"
	}
	return r
}
func (s *ServiceTUN) Start(ctx context.Context, p profile.Profile) error {
	return s.StartNamed(ctx, p, "")
}
func (s *ServiceTUN) LoadRulesDraft() (string, error) {
	if s.RoutesPath == "" {
		return "", errors.New("путь к routes.txt не настроен")
	}
	return profile.ReadRoutesText(s.RoutesPath)
}

func (s *ServiceTUN) SaveRulesDraft(text string) error {
	if s.RoutesPath == "" {
		return errors.New("путь к routes.txt не настроен")
	}
	return profile.SaveRoutesText(s.RoutesPath, text)
}

func (s *ServiceTUN) EditRules(ctx context.Context) (string, error) {
	path := s.RoutesPath
	if path == "" {
		return "", errors.New("путь к routes.txt не настроен")
	}
	if err := profile.EnsureRoutesFile(path); err != nil {
		return path, err
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return path, errors.New("routes.txt должен быть обычным файлом")
	}
	if err := exec.CommandContext(ctx, "/usr/bin/open", "-t", path).Run(); err != nil {
		return path, errors.New("не удалось открыть редактор")
	}
	return path, nil
}

func (s *ServiceTUN) RoutingRules() (string, *profile.Routes, error) {
	if s.RoutesPath == "" {
		return "", nil, errors.New("путь к routes.txt не настроен")
	}
	rules, err := profile.LoadRoutes(s.RoutesPath)
	return s.RoutesPath, rules, err
}

func (s *ServiceTUN) UsesFullWARP() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fullWARP
}

func (s *ServiceTUN) SetFullWARP(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fullWARP = enabled
}

func (s *ServiceTUN) StartNamed(ctx context.Context, p profile.Profile, name string) error {
	if s.UsesFullWARP() {
		p.Routes = nil
	} else if s.RoutesPath != "" {
		var err error
		_, p.Routes, err = s.RoutingRules()
		if err != nil {
			return err
		}
	}
	return s.startNamed(ctx, p, name, false)
}

func (s *ServiceTUN) ReconnectNamed(ctx context.Context, p profile.Profile, name string) error {
	return s.reconnectNamed(ctx, p, name, s.UsesFullWARP())
}

func (s *ServiceTUN) ReconnectWithRouting(ctx context.Context, p profile.Profile, name string, full bool) error {
	if err := s.reconnectNamed(ctx, p, name, full); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 95*time.Second)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		snapshot := s.Snapshot()
		switch snapshot.State {
		case "connected":
			if snapshot.ProfileID != core.ProfileID(p) {
				return errors.New("фоновая служба подключила другой профиль")
			}
			return nil
		case "error", "disconnected", "waiting-vpn":
			if snapshot.Error != "" {
				return errors.New(snapshot.Error)
			}
			return errors.New("туннель отключился при переподключении")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if err := s.Refresh(ctx); err != nil {
				return err
			}
		}
	}
}

func (s *ServiceTUN) reconnectNamed(ctx context.Context, p profile.Profile, name string, full bool) error {
	if full {
		p.Routes = nil
	} else {
		_, rules, err := s.RoutingRules()
		if err != nil {
			return err
		}
		p.Routes = rules
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := (&TUN{Binary: s.Binary}).checkRuntimeConfig(checkCtx, p)
	cancel()
	if err != nil {
		return err
	}
	return s.startNamed(ctx, p, name, true)
}

func (s *ServiceTUN) startNamed(ctx context.Context, p profile.Profile, name string, reconnect bool) error {
	if !p.Supported() {
		return errors.New("неподдерживаемый профиль подключения")
	}
	s.rpcMu.Lock()
	defer s.rpcMu.Unlock()
	reply, err := s.requestLocked(ctx, helperRequest{Operation: "status"})
	if err != nil {
		return err
	}
	if !reply.Info.XrayTUN {
		return errors.New("нужен помощник Xray: отключите старый VPN и запустите ow --install-helper")
	}
	if p.Type == "vless" && !reply.Info.VLESSTUN {
		return errors.New("эта версия помощника не поддерживает VLESS; отключите Openwe и обновите помощник")
	}
	if reconnect && reply.Snapshot.State == "connected" {
		if _, err := s.requestLocked(ctx, helperRequest{Operation: "disconnect"}); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = s.requestLocked(ctx, helperRequest{Operation: "connect", Profile: &p, ProfileName: name, ResumeAfterVPN: s.resumePreference(), FailFast: reconnect && reply.Info.Recovery})
	return err
}
func (s *ServiceTUN) SetResumePreference(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumeAfterVPN = enabled
}

func (s *ServiceTUN) resumePreference() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumeAfterVPN
}

func (s *ServiceTUN) UpdateResumePreference(ctx context.Context, enabled bool) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.request(ctx, helperRequest{Operation: "resume-vpn", ResumeAfterVPN: enabled}); err != nil {
		return err
	}
	s.SetResumePreference(enabled)
	return nil
}

func (s *ServiceTUN) Stop(ctx context.Context) error {
	_, err := s.request(ctx, helperRequest{Operation: "disconnect"})
	return err
}
func (s *ServiceTUN) Probe(ctx context.Context) (core.Info, error) {
	r, err := s.request(ctx, helperRequest{Operation: "status"})
	if err == nil && r.Info.XrayTUN {
		return r.Info, nil
	}
	return xray.Probe(ctx, s.Binary)
}
func (s *ServiceTUN) Validate(ctx context.Context, p profile.Profile) error {
	return xray.ValidateProfile(ctx, s.Binary, p)
}
func (s *ServiceTUN) TestProfile(ctx context.Context, p profile.Profile) (time.Duration, error) {
	return (&socks5.Proxy{Binary: s.Binary}).TestProfile(ctx, p)
}

func (s *ServiceTUN) BackgroundLogs() []core.ServiceEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.ServiceEvent(nil), s.logs...)
}
