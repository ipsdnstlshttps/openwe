package windows

import (
	"context"
	"errors"
	"io"
	"openwe/internal/core/tun"
	"openwe/internal/core/xray"
	"path/filepath"
	"time"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"openwe/internal/core"
)

const resumeAutomatic = 0x12 // PBT_APMRESUMEAUTOMATIC

const reinstallXrayHint = "Xray недоступен. Запустите установщик Openwe ещё раз."

type serviceRequest = tun.ServiceRequest
type serviceReply = tun.ServiceReply

type serviceHandler struct {
	owner      string
	executable string
}

func RunService(executable, owner string) error {
	return svc.Run(ServiceName, serviceHandler{owner: owner, executable: executable})
}

func (h serviceHandler) Execute(_ []string, commands <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: 5000}
	handle, err := openServicePipe(pipeName, h.owner)
	if err != nil {
		return true, 1
	}
	defer win.CloseHandle(handle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &tunnelSession{executable: h.executable, journal: serviceIntentJournal(h.executable, h.owner)}
	probeCtx, finishProbe := context.WithTimeout(ctx, 3*time.Second)
	info, _ := xray.Probe(probeCtx, filepath.Join(filepath.Dir(h.executable), "xray.exe"))
	finishProbe()
	info.XrayTUN, info.VLESSTUN = info.Version == bundledXrayVersion, info.Version == bundledXrayVersion
	if intent, ok := session.journal.Load(); ok && info.XrayTUN {
		_ = session.startSession(intent.Profile, intent.Name, intent.ResumeAfterVPN, false, true)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- servePipe(ctx, handle, session, info) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent}
	status <- running
	var serveErr error
	serving := true
	for serving {
		select {
		case command, ok := <-commands:
			switch {
			case !ok, command.Cmd == svc.Stop, command.Cmd == svc.Shutdown:
				serving = false
			case command.Cmd == svc.PowerEvent && command.EventType == resumeAutomatic:
				session.networkResumed()
			case command.Cmd == svc.Interrogate:
				status <- running
			}
		case serveErr = <-serveDone:
			serveDone = nil
			serving = false
		}
	}
	pending := svc.Status{State: svc.StopPending, CheckPoint: 1, WaitHint: 3000}
	status <- pending
	cancel()
	if serveDone != nil {
		<-serveDone
	}
	if done := session.requestStop(); done != nil {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		stopped := false
		for !stopped {
			select {
			case <-ticker.C:
				pending.CheckPoint++
				status <- pending
			case <-done:
				stopped = true
			}
		}
	}
	if serveErr != nil || session.stopErr != nil {
		return true, 2
	}
	return false, 0
}

func servePipe(ctx context.Context, handle win.Handle, session *tunnelSession, info core.Info) error {
	listener := rpcPipe{ctx: ctx, handle: handle}
	for ctx.Err() == nil {
		if err := listener.accept(); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if err != win.ERROR_NO_DATA {
				return err
			}
		} else {
			serveRequest(ctx, handle, session, info)
		}
		win.DisconnectNamedPipe(handle)
	}
	return nil
}

func serveRequest(parent context.Context, handle win.Handle, session *tunnelSession, info core.Info) {
	ctx, cancel := context.WithTimeout(parent, pipeIOTimeout)
	defer cancel()
	pipe := rpcPipe{ctx: ctx, handle: handle}
	var request serviceRequest
	if err := readFrame(pipe, &request); err != nil || ctx.Err() != nil {
		return
	}
	var err error
	switch request.Operation {
	case "status":
	case "connect":
		switch {
		case request.Profile == nil:
			err = errors.New("отсутствует профиль подключения")
		case !info.Available:
			err = errors.New(reinstallXrayHint)
		case !info.XrayTUN:
			err = errors.New("системной службе нужен Xray " + bundledXrayVersion)
		default:
			err = session.start(*request.Profile, request.Name, request.ResumeAfterVPN, request.VerifyInternet)
		}
	case "resume-vpn":
		err = session.setResumePreference(request.ResumeAfterVPN)
	case "disconnect":
		session.mu.Lock()
		err = session.journal.Clear()
		session.mu.Unlock()
		session.requestStop()
		session.mu.Lock()
		if err == nil {
			err = session.stopErr
		}
		session.mu.Unlock()
	default:
		err = errors.New("неизвестный запрос к службе Openwe")
	}
	state, events := session.snapshot()
	reply := serviceReply{State: state, Events: events, Info: info}
	if err != nil {
		reply.Error = err.Error()
	}
	if writeFrame(pipe, reply) == nil {
		// DisconnectNamedPipe discards unread data. The client acknowledges
		// reading the reply, with a deadline for a client that disappears.
		_, _ = io.ReadFull(pipe, make([]byte, 1))
	}
}
