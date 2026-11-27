package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	win "golang.org/x/sys/windows"
	"openwe/internal/core"
)

func TestServicePipeStatusAndCancellation(t *testing.T) {
	user, err := win.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("\\\\.\\pipe\\Openwe.test.%d", os.Getpid())
	server, err := openServicePipe(name, user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer win.CloseHandle(server)
	// An overlapped accept must be cancelled and drained before reusing the
	// same endpoint. The test changes no system services or routes.
	expiring, cancelAccept := context.WithTimeout(t.Context(), 100*time.Millisecond)
	err = (rpcPipe{ctx: expiring, handle: server}).accept()
	cancelAccept()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected result from cancelled accept: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		if err := (rpcPipe{ctx: ctx, handle: server}).accept(); err != nil {
			done <- err
			return
		}
		serveRequest(ctx, server, &tunnelSession{}, core.Info{})
		done <- win.DisconnectNamedPipe(server)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && err != win.ERROR_PIPE_NOT_CONNECTED && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("pipe server did not finish")
		}
	}()
	client, err := win.CreateFile(win.StringToUTF16Ptr(name), pipeAccess, 0, nil, win.OPEN_EXISTING,
		win.FILE_FLAG_OVERLAPPED|win.SECURITY_SQOS_PRESENT|win.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer win.CloseHandle(client)
	var pid uint32
	if err := win.GetNamedPipeServerProcessId(client, &pid); err != nil || pid != uint32(os.Getpid()) {
		t.Fatalf("wrong pipe owner: %d, %v", pid, err)
	}
	channel := rpcPipe{ctx: ctx, handle: client}
	if err := writeFrame(channel, serviceRequest{Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	var reply serviceReply
	if err := readFrame(channel, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Error != "" || reply.State.Mode != "tun" || reply.State.State != "disconnected" {
		t.Fatal("invalid initial status")
	}
	if _, err := channel.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
}
