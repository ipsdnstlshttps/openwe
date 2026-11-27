package tun

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"openwe/internal/core"
	"openwe/internal/core/socks5"
	"openwe/internal/core/xray"
	"openwe/internal/profile"
)

type ServiceRequest struct {
	Operation      string
	Profile        *profile.Profile `json:",omitempty"`
	Name           string           `json:",omitempty"`
	ResumeAfterVPN bool             `json:",omitempty"`
	VerifyInternet bool             `json:",omitempty"`
}

type ServiceReply struct {
	State  core.Snapshot
	Events []core.ServiceEvent
	Info   core.Info
	Error  string `json:",omitempty"`
}

// ServiceClient controls the service without owning its tunnel or Xray process.
type ServiceClient struct {
	Binary     string
	RoutesPath string
	Exchange   func(context.Context, ServiceRequest) (ServiceReply, error)
	IOTimeout  time.Duration
	StartWait  time.Duration
	StopWait   time.Duration

	rpcMu          sync.Mutex
	mu             sync.Mutex
	state          core.Snapshot
	logs           []core.ServiceEvent
	full           bool
	resumeAfterVPN bool

	cancel context.CancelFunc
	done   chan struct{}
}

func (s *ServiceClient) request(ctx context.Context, request ServiceRequest) (ServiceReply, error) {
	s.rpcMu.Lock()
	defer s.rpcMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.IOTimeout)
	defer cancel()
	reply, err := s.Exchange(ctx, request)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil || request.Operation == "status" {
			s.state = core.Snapshot{Mode: "tun", State: "error", Error: err.Error()}
		}
		return reply, err
	}
	s.state, s.logs = reply.State, reply.Events
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func (s *ServiceClient) Attach(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		refresh := time.NewTicker(750 * time.Millisecond)
		defer refresh.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-refresh.C:
				_ = s.Refresh(ctx)
			}
		}
	}()
}

func (s *ServiceClient) Detach() {
	if s.cancel != nil {
		s.cancel()
		<-s.done
	}
}

func (s *ServiceClient) Refresh(ctx context.Context) error {
	_, err := s.request(ctx, ServiceRequest{Operation: "status"})
	return err
}

func (s *ServiceClient) Snapshot() core.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.State == "" {
		return core.Snapshot{Mode: "tun", State: "disconnected"}
	}
	return s.state
}

func (s *ServiceClient) BackgroundLogs() []core.ServiceEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.logs)
}

func (s *ServiceClient) Probe(ctx context.Context) (core.Info, error) {
	reply, err := s.request(ctx, ServiceRequest{Operation: "status"})
	return reply.Info, err
}

func (s *ServiceClient) Validate(ctx context.Context, p profile.Profile) error {
	return xray.ValidateProfile(ctx, s.Binary, p)
}

func (s *ServiceClient) TestProfile(ctx context.Context, p profile.Profile) (time.Duration, error) {
	return (&socks5.Proxy{Binary: s.Binary}).TestProfile(ctx, p)
}

func (s *ServiceClient) LoadRulesDraft() (string, error) { return profile.ReadRoutesText(s.RoutesPath) }
func (s *ServiceClient) SaveRulesDraft(text string) error {
	return profile.SaveRoutesText(s.RoutesPath, text)
}

func (s *ServiceClient) SetFullWARP(full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.full = full
}

func (s *ServiceClient) UsesFullWARP() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.full
}

func (s *ServiceClient) SetResumePreference(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumeAfterVPN = enabled
}

func (s *ServiceClient) UpdateRemoteResumePreference(ctx context.Context, enabled bool) error {
	_, err := s.request(ctx, ServiceRequest{Operation: "resume-vpn", ResumeAfterVPN: enabled})
	if err == nil {
		s.SetResumePreference(enabled)
	}
	return err
}

func (s *ServiceClient) connect(ctx context.Context, p profile.Profile, name string, verifyInternet bool) (ServiceReply, error) {
	s.mu.Lock()
	resume := s.resumeAfterVPN
	s.mu.Unlock()
	return s.request(ctx, ServiceRequest{Operation: "connect", Profile: &p, Name: name, ResumeAfterVPN: resume, VerifyInternet: verifyInternet})
}

func (s *ServiceClient) withRouting(p profile.Profile, full bool) (profile.Profile, error) {
	p.Routes = nil
	if !full {
		var err error
		p.Routes, err = profile.LoadRoutes(s.RoutesPath)
		if err != nil {
			return p, err
		}
	}
	return p, p.Validate()
}

func (s *ServiceClient) Start(ctx context.Context, p profile.Profile) error {
	return s.StartNamed(ctx, p, "")
}

func (s *ServiceClient) StartNamed(ctx context.Context, p profile.Profile, name string) error {
	p, err := s.withRouting(p, s.UsesFullWARP())
	if err != nil {
		return err
	}
	_, err = s.connect(ctx, p, name, false)
	return err
}

func (s *ServiceClient) ReconnectNamed(ctx context.Context, p profile.Profile, name string) error {
	return s.ReconnectWithRouting(ctx, p, name, s.UsesFullWARP())
}

func (s *ServiceClient) ReconnectWithRouting(ctx context.Context, p profile.Profile, name string, full bool) error {
	p, err := s.withRouting(p, full)
	if err != nil {
		return err
	}
	if err := s.Validate(ctx, p); err != nil {
		return err
	}
	if err := s.Stop(ctx); err != nil {
		return err
	}
	reply, err := s.connect(ctx, p, name, true)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.StartWait)
	defer cancel()
	if err := s.awaitState(ctx, reply.State, "starting", "connected"); err != nil {
		return err
	}
	if s.Snapshot().ProfileID != core.ProfileID(p) {
		return errors.New("системная служба подключила другой профиль")
	}
	return nil
}

func (s *ServiceClient) Stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.StopWait)
	defer cancel()
	reply, err := s.request(ctx, ServiceRequest{Operation: "disconnect"})
	if err != nil {
		return err
	}
	return s.awaitState(ctx, reply.State, "stopping", "disconnected")
}

func (s *ServiceClient) awaitState(ctx context.Context, state core.Snapshot, pending, target string) error {
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	for {
		switch state.State {
		case target:
			return nil
		case pending:
		default:
			if state.Error != "" {
				return errors.New(state.Error)
			}
			return errors.New("служба не подтвердила завершение операции")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
			reply, err := s.request(ctx, ServiceRequest{Operation: "status"})
			if err != nil {
				return err
			}
			state = reply.State
		}
	}
}
