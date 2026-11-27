package windows

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"
	"openwe/internal/profile"
)

const (
	WorkerCommand      = "--windows-xray-worker"
	bundledXrayVersion = "26.11.9"
	maxWorkerRequest   = 256 * 1024
	workerStopTimeout  = 10 * time.Second
	workerStartTimeout = 15 * time.Second
)

type workerRequest struct {
	Profile           profile.Profile
	Peer              netip.Addr
	NativeIPv6        bool
	OutboundInterface string
}

type xrayWorker struct {
	stop     io.Closer
	stopOnce sync.Once
	*processExit
}

type processExit struct {
	done chan struct{}
	err  error
}

func waitForProcess(cmd *exec.Cmd) *processExit {
	exit := &processExit{done: make(chan struct{})}
	go func() {
		exit.err = cmd.Wait()
		close(exit.done)
	}()
	return exit
}

// The supervising process owns the input pipe. EOF requests shutdown even
// if the service exits unexpectedly. The TUI never holds this pipe.
func startWorker(executable string, request workerRequest, reports *routingDiagnostics) (*xrayWorker, error) {
	if _, err := os.Stat(filepath.Join(filepath.Dir(executable), "xray.exe")); os.IsNotExist(err) {
		return nil, errors.New(reinstallXrayHint)
	}
	data, err := json.Marshal(request)
	if err != nil || len(data) > maxWorkerRequest {
		return nil, errors.New("не удалось подготовить параметры Xray для Windows")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, errors.New("не удалось открыть канал к процессу Openwe")
	}
	defer reader.Close()
	cmd := exec.Command(executable, WorkerCommand)
	cmd.Stdin = reader
	if reports != nil {
		cmd.Stdout = reports
	}
	cmd.Dir = filepath.Dir(executable)
	// Give the worker a console shared only with the Xray it starts. The
	// console of the TUI or Service Control Manager is never used.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: win.CREATE_NEW_CONSOLE}
	if err := cmd.Start(); err != nil {
		writer.Close()
		return nil, errors.New("не удалось запустить фоновый процесс Xray")
	}
	reader.Close()
	worker := &xrayWorker{stop: writer, processExit: waitForProcess(cmd)}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data)))
	if _, err := writer.Write(append(frame, data...)); err == nil {
		return worker, nil
	}
	writer.Close()
	<-worker.done
	return nil, errors.New("не удалось передать параметры фоновому процессу Xray")
}

func (w *xrayWorker) shutdown(ctx context.Context) error {
	w.stopOnce.Do(func() { w.stop.Close() })
	select {
	case <-w.done:
		if w.err != nil {
			return errors.New("Xray завершился без подтверждения штатной остановки")
		}
		return nil
	case <-ctx.Done():
		return errors.New("ожидание остановки Xray превысило время")
	}
}

// RunWorker accepts a typed profile on a private inherited pipe. It can
// start only the installed copy of Xray from its own directory.
func RunWorker(directory string, input io.Reader, output io.Writer) int {
	var size uint32
	if err := binary.Read(input, binary.BigEndian, &size); err != nil || size == 0 || size > maxWorkerRequest {
		return 1
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(input, data); err != nil {
		return 1
	}
	var request workerRequest
	if err := json.Unmarshal(data, &request); err != nil {
		return 1
	}
	config, err := buildTUNConfig(request.Profile, request.Peer, request.NativeIPv6, request.OutboundInterface)
	if err != nil {
		return 1
	}
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		_, _ = io.Copy(io.Discard, input)
	}()
	if request.Profile.Routes == nil {
		output = nil
	}
	if err := runOwnedXray(filepath.Join(directory, "xray.exe"), config, stop, output); err != nil {
		return 1
	}
	return 0
}

func runOwnedXray(binaryPath string, config []byte, stop <-chan struct{}, output io.Writer) error {
	select {
	case <-stop:
		return nil
	default:
	}
	job, err := win.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer win.CloseHandle(job)
	var limit win.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = win.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := win.SetInformationJobObject(job, win.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		return err
	}

	logReader, logWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer logReader.Close()
	defer logWriter.Close()
	cmd := exec.Command(binaryPath, "run", "-c", "stdin:")
	cmd.Dir = filepath.Dir(binaryPath)
	cmd.Stdout, cmd.Stderr = logWriter, logWriter
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: win.CREATE_NEW_PROCESS_GROUP}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	logWriter.Close()
	// Attach the child to the Job Object before sending its configuration.
	// Before the pipe is filled, Xray cannot create a TUN or change routes.
	process, err := win.OpenProcess(win.PROCESS_SET_QUOTA|win.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = win.AssignProcessToJobObject(job, process)
		win.CloseHandle(process)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	started := make(chan time.Time, 1)
	go watchXrayOutput(logReader, started, output)
	if _, err = in.Write(config); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	in.Close()
	exit := waitForProcess(cmd)
	err = superviseXray(uint32(cmd.Process.Pid), exit, started, stop)
	select {
	case <-exit.done:
	default:
		// A failed graceful stop must never leave an unmanaged Xray alive.
		if win.TerminateJobObject(job, 1) != nil {
			cmd.Process.Kill()
		}
		<-exit.done
	}
	return err
}

// Report startup and aggregate route matches without logging raw Xray output.
func watchXrayOutput(input io.Reader, started chan<- time.Time, output io.Writer) {
	reader := bufio.NewReaderSize(input, 16*1024)
	for {
		line, err := reader.ReadSlice('\n')
		if started != nil && bytes.HasSuffix(bytes.TrimSpace(line), []byte("core: Xray "+bundledXrayVersion+" started")) {
			started <- time.Now()
			started = nil
			if output == nil {
				_, _ = io.Copy(io.Discard, reader)
				return
			}
		}
		if output != nil {
			if event := routingEvent(string(line)); event != 0 {
				_, _ = output.Write([]byte{event})
			}
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}

func superviseXray(pid uint32, exit *processExit, started <-chan time.Time, stop <-chan struct{}) error {
	select {
	case <-exit.done:
		return errors.New("Xray завершился до команды отключения")
	case <-stop:
	}
	startupDeadline := time.NewTimer(workerStartTimeout)
	defer startupDeadline.Stop()
	select {
	case <-exit.done:
		return exit.err
	case <-startupDeadline.C:
		return errors.New("Xray не завершил настройку Wintun")
	case ready := <-started:
		// The CLI installs its console handler just after Start and initial GC.
		settle := time.NewTimer(time.Until(ready.Add(time.Second)))
		defer settle.Stop()
		select {
		case <-exit.done:
			return exit.err
		case <-settle.C:
		}
	}
	if err := win.GenerateConsoleCtrlEvent(win.CTRL_BREAK_EVENT, pid); err != nil {
		return err
	}
	stopDeadline := time.NewTimer(workerStopTimeout)
	defer stopDeadline.Stop()
	select {
	case <-exit.done:
		return exit.err
	case <-stopDeadline.C:
		return errors.New("Xray не завершился штатно")
	}
}
