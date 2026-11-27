package windows

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"
)

const (
	ServiceName    = "Openwe"
	ServiceCommand = "--windows-service"
	pipeName       = "\\\\.\\pipe\\Openwe.v1"
	pipeAccess     = win.FILE_READ_DATA | win.FILE_WRITE_DATA | win.FILE_READ_ATTRIBUTES | win.SYNCHRONIZE
	pipeIOTimeout  = 2 * time.Second
	pipeMaxFrame   = 256 * 1024
)

func openServicePipe(name, owner string) (win.Handle, error) {
	sid, err := win.StringToSid(owner)
	if err != nil || sid.String() != owner {
		return win.InvalidHandle, errors.New("некорректный SID владельца Windows-службы")
	}
	// Individual access rights prevent the owner from creating server instances.
	sddl := fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;%#x;;;%s)", pipeAccess, sid)
	descriptor, err := win.SecurityDescriptorFromString(sddl)
	if err != nil {
		return win.InvalidHandle, err
	}
	security := win.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(win.SecurityAttributes{})), SecurityDescriptor: descriptor,
	}
	return win.CreateNamedPipe(win.StringToUTF16Ptr(name),
		win.PIPE_ACCESS_DUPLEX|win.FILE_FLAG_OVERLAPPED|win.FILE_FLAG_FIRST_PIPE_INSTANCE,
		win.PIPE_REJECT_REMOTE_CLIENTS, 1, 64*1024, 64*1024, 0, &security)
}

func dialServicePipe(ctx context.Context) (win.Handle, error) {
	path := win.StringToUTF16Ptr(pipeName)
	retry := time.NewTicker(40 * time.Millisecond)
	defer retry.Stop()
	for {
		if ctx.Err() != nil {
			return win.InvalidHandle, ctx.Err()
		}
		handle, err := win.CreateFile(path, pipeAccess, 0, nil, win.OPEN_EXISTING,
			win.FILE_FLAG_OVERLAPPED|win.SECURITY_SQOS_PRESENT|win.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			var pid uint32
			if err := win.GetNamedPipeServerProcessId(handle, &pid); err == nil && pid != 0 && pid == serviceProcessID() {
				return handle, nil
			}
			win.CloseHandle(handle)
			return win.InvalidHandle, errors.New("канал Openwe не принадлежит системной службе")
		}
		if err != win.ERROR_PIPE_BUSY && err != win.ERROR_FILE_NOT_FOUND && err != win.ERROR_PIPE_NOT_CONNECTED {
			return win.InvalidHandle, errors.New("нет доступа к службе Openwe")
		}
		select {
		case <-ctx.Done():
			return win.InvalidHandle, errors.New("служба Openwe недоступна")
		case <-retry.C:
		}
	}
}

func serviceProcessID() uint32 {
	status, err := queryServiceStatus()
	if err != nil || status.CurrentState != win.SERVICE_RUNNING {
		return 0
	}
	return status.ProcessId
}

func queryServiceStatus() (win.SERVICE_STATUS_PROCESS, error) {
	var status win.SERVICE_STATUS_PROCESS
	manager, err := win.OpenSCManager(nil, nil, win.SC_MANAGER_CONNECT)
	if err != nil {
		return status, err
	}
	defer win.CloseServiceHandle(manager)
	service, err := win.OpenService(manager, win.StringToUTF16Ptr(ServiceName), win.SERVICE_QUERY_STATUS)
	if err != nil {
		return status, err
	}
	defer win.CloseServiceHandle(service)
	var needed uint32
	err = win.QueryServiceStatusEx(service, win.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&status)), uint32(unsafe.Sizeof(status)), &needed)
	return status, err
}

func ServiceInstalled() bool {
	_, err := queryServiceStatus()
	return err == nil
}

type rpcPipe struct {
	ctx    context.Context
	handle win.Handle
}

func (p rpcPipe) operation(start func(*win.Overlapped, *uint32) error) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	event, err := win.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer win.CloseHandle(event)
	overlapped := win.Overlapped{HEvent: event}
	var count uint32
	if err := start(&overlapped, &count); err != win.ERROR_IO_PENDING {
		return int(count), err
	}
	for p.ctx.Err() == nil {
		result, err := win.WaitForSingleObject(event, 50)
		if err != nil {
			win.CancelIoEx(p.handle, &overlapped)
			win.GetOverlappedResult(p.handle, &overlapped, &count, true)
			return int(count), err
		}
		if result == win.WAIT_OBJECT_0 {
			err := win.GetOverlappedResult(p.handle, &overlapped, &count, false)
			return int(count), err
		}
	}
	// Windows may still be using the buffers until completion after cancel.
	win.CancelIoEx(p.handle, &overlapped)
	win.GetOverlappedResult(p.handle, &overlapped, &count, true)
	return int(count), p.ctx.Err()
}

func (p rpcPipe) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	// The overlapped operation can keep using this memory after ReadFile
	// returns. Pin it until completion or confirmed cancellation.
	var pinned runtime.Pinner
	pinned.Pin(&buffer[0])
	defer pinned.Unpin()
	n, err := p.operation(func(overlapped *win.Overlapped, count *uint32) error {
		return win.ReadFile(p.handle, buffer, count, overlapped)
	})
	if err == win.ERROR_BROKEN_PIPE || err == win.ERROR_NO_DATA || (n == 0 && err == nil) {
		err = io.EOF
	}
	return n, err
}

func (p rpcPipe) Write(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	var pinned runtime.Pinner
	pinned.Pin(&buffer[0])
	defer pinned.Unpin()
	n, err := p.operation(func(overlapped *win.Overlapped, count *uint32) error {
		return win.WriteFile(p.handle, buffer, count, overlapped)
	})
	if err == nil && n < len(buffer) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (p rpcPipe) accept() error {
	_, err := p.operation(func(overlapped *win.Overlapped, _ *uint32) error {
		return win.ConnectNamedPipe(p.handle, overlapped)
	})
	if err == win.ERROR_PIPE_CONNECTED {
		return nil
	}
	return err
}

func readFrame(reader io.Reader, result any) error {
	var size uint32
	if err := binary.Read(reader, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > pipeMaxFrame {
		return errors.New("недопустимый размер сообщения Openwe")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(reader, data); err != nil {
		return err
	}
	if err := json.Unmarshal(data, result); err != nil {
		return errors.New("некорректное сообщение Openwe")
	}
	return nil
}

func writeFrame(writer io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil || len(data) > pipeMaxFrame {
		return errors.New("не удалось подготовить сообщение Openwe")
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data)))
	_, err = writer.Write(append(frame, data...))
	return err
}
