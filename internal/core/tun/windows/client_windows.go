package windows

import (
	"context"
	"errors"
	"time"

	win "golang.org/x/sys/windows"
	"openwe/internal/core/tun"
)

// StartupWait includes the service's retries and final cleanup.
const StartupWait = sessionStartBudget + sessionStopTimeout + 5*time.Second

type ServiceTUN struct{ *tun.ServiceClient }

func NewServiceClient(binary, routesPath string) *ServiceTUN {
	return &ServiceTUN{&tun.ServiceClient{Binary: binary, RoutesPath: routesPath, Exchange: exchangeServiceRequest, IOTimeout: pipeIOTimeout, StartWait: StartupWait, StopWait: sessionStopTimeout + 2*time.Second}}
}

func (s *ServiceTUN) UpdateResumePreference(ctx context.Context, enabled bool) error {
	return s.UpdateRemoteResumePreference(ctx, enabled)
}

// CheckInstalledService verifies authenticated IPC and the bundled Xray as the
// original user before the installer opens the interactive client.
func CheckInstalledService() error {
	ctx, cancel := context.WithTimeout(context.Background(), pipeIOTimeout)
	defer cancel()
	client := NewServiceClient("", "")
	info, err := client.Probe(ctx)
	if err != nil {
		return err
	}
	if !info.Available {
		return errors.New(reinstallXrayHint)
	}
	if !info.XrayTUN || !info.VLESSTUN || client.Snapshot().Mode != "tun" {
		return errors.New("служба Openwe не подтвердила готовность Xray для TUN")
	}
	return nil
}

func exchangeServiceRequest(ctx context.Context, request serviceRequest) (serviceReply, error) {
	var reply serviceReply
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	handle, err := dialServicePipe(ctx)
	if err != nil {
		return reply, err
	}
	defer win.CloseHandle(handle)
	pipe := rpcPipe{ctx: ctx, handle: handle}
	if err := writeFrame(pipe, request); err != nil {
		return reply, errors.New("не удалось передать запрос службе Openwe")
	}
	if err := readFrame(pipe, &reply); err != nil {
		return reply, errors.New("служба Openwe не ответила")
	}
	_, _ = pipe.Write([]byte{1})
	return reply, nil
}
