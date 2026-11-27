package linux

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"openwe/internal/core/tun"
)

const (
	replySize  = 64 * 1024
	rpcTimeout = 3 * time.Second
)

func ServiceInstalled() bool {
	info, err := os.Lstat(socketPath)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

type ServiceTUN struct{ *tun.ServiceClient }

func NewServiceClient(binary, routes string) *ServiceTUN {
	return &ServiceTUN{&tun.ServiceClient{
		Binary: binary, RoutesPath: routes, Exchange: exchangeServiceRequest,
		IOTimeout: rpcTimeout, StartWait: StartupWait, StopWait: 10 * time.Second,
	}}
}

func (s *ServiceTUN) UpdateResumePreference(ctx context.Context, enabled bool) error {
	return s.UpdateRemoteResumePreference(ctx, enabled)
}

var ErrMaintenanceUnsupported = errors.New("неизвестная операция службы Linux")

func PrepareMaintenance(ctx context.Context, enabled bool) error {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	operation := "cancel-maintenance"
	if enabled {
		operation = "prepare-maintenance"
	}
	reply, err := exchangeServiceRequest(ctx, tun.ServiceRequest{Operation: operation})
	if err != nil {
		return err
	}
	if reply.Error == ErrMaintenanceUnsupported.Error() {
		return ErrMaintenanceUnsupported
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}

func exchangeServiceRequest(ctx context.Context, req tun.ServiceRequest) (tun.ServiceReply, error) {
	var result tun.ServiceReply
	if err := ctx.Err(); err != nil {
		return result, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return result, errors.New("системная служба Openwe недоступна")
	}
	defer conn.Close()
	if uid, err := peerUID(conn.(*net.UnixConn)); err != nil || uid != 0 {
		return result, errors.New("сокет Openwe не принадлежит системной службе")
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return result, errors.New("не удалось передать запрос службе Openwe")
	}
	if err := json.NewDecoder(io.LimitReader(conn, replySize)).Decode(&result); err != nil {
		return result, errors.New("системная служба Openwe не ответила")
	}
	return result, nil
}
