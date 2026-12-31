package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A create starts one detached copy of this binary as the instance user.
// Its only inherited descriptor is a one-shot readiness/error pipe. There is
// no connection to fleetd or the GUI for the lifetime of the desktop.
type startResult struct {
	Session Session
	Code    int
	Error   string
}

func launch(ctx context.Context, s Session) (Session, error) {
	cmd := exec.Command("/proc/self/exe", "desktop-helper", "supervise", s.ID, s.Environment, s.Name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	reader, writer, err := os.Pipe()
	if err != nil {
		return Session{}, err
	}
	defer reader.Close()
	cmd.ExtraFiles = []*os.File{writer}
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		return Session{}, fmt.Errorf("starting desktop supervisor: %w", err)
	}
	defer cmd.Process.Release()
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Signal(unix.SIGTERM) })
	defer stop()
	var result startResult
	if err := json.NewDecoder(reader).Decode(&result); err != nil {
		return Session{}, fmt.Errorf("desktop supervisor ended before startup: %w", err)
	}
	if result.Code == ExitDuplicate {
		return Session{}, errTaken
	}
	if result.Code != 0 {
		return Session{}, errors.New(result.Error)
	}
	return result.Session, nil
}

func supervise(ctx context.Context, base string, s Session) (err error) {
	var st unix.Stat_t
	if unix.Fstat(3, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return errors.New("missing desktop startup pipe")
	}
	pipe := os.NewFile(3, "desktop-start")
	defer func() {
		if pipe != nil {
			if err != nil {
				_ = json.NewEncoder(pipe).Encode(startResult{Code: helperStatus(err), Error: err.Error()})
			}
			_ = pipe.Close()
		}
	}()
	lease, err := reserve(base, &s)
	if err != nil {
		return err
	}
	dir := lease.Name()
	stop, err := serve(ctx, dir, s.Environment, func() error {
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
			return err
		}
		if err := json.NewEncoder(pipe).Encode(startResult{Session: s}); err != nil {
			return err
		}
		_ = pipe.Close()
		pipe = nil
		return nil
	})
	// The listener is gone and the desktop's children have exited. Drop the
	// temporary profile, including the X authority and every private socket.
	if lock, lockErr := lockDir(base, 0); lockErr == nil {
		removeSessionDir(dir)
		_ = lock.Close()
	}
	_ = lease.Close()
	if stop != nil {
		_, _ = stop.Write([]byte{1})
		_ = stop.Close()
	}
	return err
}

func privateListener(dir, name string) (net.Listener, error) {
	path := filepath.Join(dir, name)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func serve(ctx context.Context, dir, environment string, ready func() error) (net.Conn, error) {
	// A DE commonly starts programs that daemonize, sometimes creating their
	// own process groups. Adopt and reap those too. Pdeathsig belongs to the
	// spawning thread on Linux, so keep this thread until teardown.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return nil, fmt.Errorf("supervising desktop processes: %w", err)
	}
	children := make(chan os.Signal, 1)
	signal.Notify(children, unix.SIGCHLD)
	defer signal.Stop(children)

	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	defer w.Close()
	var logs desktopLog
	go func() { _, _ = io.Copy(&logs, r) }()
	procs := &processes{log: w}
	defer procs.terminate()

	stop, err := net.Listen("unix", filepath.Join(dir, "stop.sock"))
	if err != nil {
		return nil, err
	}
	defer stop.Close()
	if err = procs.startDesktop(ctx, dir, environment); err != nil {
		if detail := logs.tail(); detail != "" {
			err = fmt.Errorf("%w\n%s", err, detail)
		}
		return nil, err
	}
	if procs.shutdown != nil {
		rememberNestedDisplays(dir, "/tmp", os.Getpid())
	}
	ownerCtx, cancelOwners := context.WithCancel(ctx)
	defer cancelOwners()
	sets := make(chan net.Conn)
	clipboard, err := listenClipboard(ownerCtx, dir, sets)
	if err != nil {
		return nil, err
	}
	defer clipboard.Close()
	if environment == "hyprland" {
		pointers, err := listenHyprlandPointer(ownerCtx, dir)
		if err != nil {
			return nil, err
		}
		defer pointers.Close()
	}
	if err = ready(); err != nil {
		return nil, err
	}
	request := make(chan net.Conn, 1)
	go func() {
		c, _ := stop.Accept()
		request <- c
	}()
	for {
		select {
		case c := <-request:
			return c, nil
		case c := <-sets:
			serveClipboardSet(ctx, dir, environment, c)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-children:
			if _, err := procs.reap(); err != nil {
				return nil, err
			}
		}
	}
}

// Processes are started, probed and waited on from one goroutine, so wait4
// can collect the desktop's orphaned children without racing Cmd.Wait.
type processes struct {
	log              *os.File
	display, session int
	shutdown         *os.File
}

func (p *processes) start(cmd *exec.Cmd, required *int) error {
	cmd.Stdout, cmd.Stderr = p.log, p.log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Losing the supervisor closes the display. Let dbus-run-session
	// follow the desktop's exit so it can still shut down its bus.
	if required == &p.display {
		cmd.SysProcAttr.Pdeathsig = unix.SIGTERM
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if required != nil {
		*required = cmd.Process.Pid
	}
	return cmd.Process.Release()
}

// reap reports whether any child still runs and which required program ended.
func (p *processes) reap() (bool, error) {
	var exited error
	for {
		var status unix.WaitStatus
		id, err := unix.Wait4(-1, &status, unix.WNOHANG, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.ECHILD) {
			return false, exited
		}
		if err != nil {
			return false, err
		}
		if id == 0 {
			return true, exited
		}
		switch id {
		case p.display:
			p.display = 0
			exited = fmt.Errorf("TigerVNC stopped (exit %d)", status.ExitStatus())
		case p.session:
			p.session = 0
			exited = fmt.Errorf("desktop session stopped (exit %d)", status.ExitStatus())
		}
	}
}

func (p *processes) terminate() {
	// Allow the desktop to tear down its nested displays (including their
	// Xwayland sockets) while its D-Bus and X server are still available.
	// The launcher knows its children. Never trust a PID from a file.
	if p.shutdown != nil {
		_, err := io.WriteString(p.shutdown, "stop\n")
		_ = p.shutdown.Close()
		deadline := time.Now().Add(1500 * time.Millisecond)
		for err == nil && p.session > 0 && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
			_, err = p.reap()
		}
	}
	if p.session > 0 {
		_ = unix.Kill(-p.session, unix.SIGTERM)
	}
	// Reap between passes. Once a parent dies its children become ours.
	// Only signal our own, still unreaped children, never a PID from disk.
	start := time.Now()
	for {
		if live, _ := p.reap(); !live {
			return
		}
		sig := unix.SIGTERM
		if time.Since(start) > 2*time.Second {
			sig = unix.SIGKILL
		}
		others := false
		files, _ := filepath.Glob("/proc/self/task/*/children")
		for _, file := range files {
			raw, _ := os.ReadFile(file)
			for _, field := range strings.Fields(string(raw)) {
				if id, err := strconv.Atoi(field); err == nil && id > 1 && id != p.display {
					others = true
					_ = unix.Kill(id, sig)
				}
			}
		}
		if p.display > 0 && (!others || time.Since(start) >= time.Second) {
			_ = unix.Kill(p.display, sig)
		}
		if time.Since(start) > 5*time.Second {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Bound diagnostics even if a broken session floods stderr overnight.
type desktopLog struct {
	mu   sync.Mutex
	data []byte
}

func (l *desktopLog) Write(b []byte) (int, error) {
	const limit = 4096
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = append(l.data, b...)
	if len(l.data) > limit {
		l.data = l.data[:copy(l.data, l.data[len(l.data)-limit:])]
	}
	return len(b), nil
}

func (l *desktopLog) tail() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(string(l.data))
}
