//go:build !nok8s

// Package gui runs the fleet desktop GUI: the bridge (a loopback server inside
// this process that does the fleet work) and the Electron app that draws it.
//
// BOUNDARY: client code, like internal/tui (depguard, .golangci.yml).
package gui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/assets"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/bridge"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/electron"
)

const (
	// envApp names a built gui/dist to run instead of the embedded app.
	envApp = "FLEET_GUI_APP"
	// envReady is set in a detached GUI: it reports on descriptor 3 that its
	// window is up, or why it is not.
	envReady = "FLEET_GUI_READY"
	// envFirstRun carries whether this machine had no ~/.fleet.
	envFirstRun = "FLEET_GUI_FIRST_RUN"

	startTimeout = 60 * time.Second
	maxLogSize   = 4 << 20
)

// Options is how to run the GUI.
type Options struct {
	// Foreground stays attached to the terminal.
	Foreground bool
	// Desktop raises this running session in the new or existing window.
	Desktop string
	// Stderr receives progress for the user.
	Stderr io.Writer
}

func dir() string { return filepath.Join(fleetpaths.Dir(), "gui") }

// Run opens the GUI, or brings a running one to the front.
func Run(ctx context.Context, opts Options) error {
	target, err := parseDesktopTarget(opts.Desktop)
	if err != nil {
		return err
	}
	if err := checkDisplay(); err != nil {
		return err
	}
	firstRun := os.Getenv(envFirstRun) == "1"
	if _, err := os.Stat(fleetpaths.Dir()); errors.Is(err, os.ErrNotExist) && !fleetclient.IsRemote() {
		firstRun = true
	}
	if _, err := fleetpaths.EnsureDir(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir(), 0o700); err != nil {
		return err
	}
	if focusRunning() {
		return target.open(ctx)
	}
	app, err := appDir()
	if err != nil {
		return err
	}
	bin, err := electron.Ensure(ctx, filepath.Join(dir(), "electron"), progress(opts.Stderr))
	if err != nil {
		return err
	}
	if !opts.Foreground {
		if err := detach(firstRun); err != nil {
			return err
		}
		return target.open(ctx)
	}
	return serve(ctx, app, bin, firstRun, target)
}

func checkDisplay() error {
	if runtime.GOOS == "darwin" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return nil
	}
	return errors.New("the GUI needs a display (neither DISPLAY nor WAYLAND_DISPLAY is set). Run `fleet tui` for the terminal UI")
}

// appDir is the Electron app's folder.
func appDir() (string, error) {
	if p := os.Getenv(envApp); p != "" {
		return filepath.Abs(p)
	}
	return assets.Install(filepath.Join(dir(), "app"))
}

// progress draws a download on w when it is a terminal.
func progress(w io.Writer) electron.Progress {
	f, ok := w.(*os.File)
	if !ok {
		return nil
	}
	if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return nil
	}
	var last time.Time
	return func(done, total int64) {
		if time.Since(last) < 100*time.Millisecond && done != total {
			return
		}
		last = time.Now()
		if total > 0 {
			fmt.Fprintf(w, "\rDownloading Electron %s  %d%%", electron.Version, done*100/total)
		} else {
			fmt.Fprintf(w, "\rDownloading Electron %s  %d MB", electron.Version, done>>20)
		}
		if done == total {
			fmt.Fprintln(w)
		}
	}
}

// ---- one GUI per user ----------------------------------------------------------

// running is what a running GUI leaves in its lock file.
type running struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

func lockPath() string { return filepath.Join(dir(), "gui.lock") }

// takeLock makes this process the user's one GUI. held reports another is.
func takeLock() (f *os.File, held bool, err error) {
	f, err = os.OpenFile(lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return f, false, nil
}

func writeRunning(f *os.File, r running) error {
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.WriteAt(body, 0)
	return err
}

// focusRunning brings a GUI that is already running to the front.
func focusRunning() bool {
	f, held, err := takeLock()
	if err != nil || !held {
		if f != nil {
			_ = f.Close()
		}
		return false
	}
	// It may still be on its way up.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		raw, err := os.ReadFile(lockPath())
		var r running
		if err != nil || json.Unmarshal(raw, &r) != nil || r.Addr == "" {
			continue
		}
		resp, err := http.Post("http://"+r.Addr+"/focus?token="+url.QueryEscape(r.Token), "", nil)
		if err != nil {
			continue
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusNoContent
	}
	return false
}

// ---- detached ------------------------------------------------------------------

// detach runs the GUI in a session of its own and returns once its window is
// up, so the terminal it was started from can close.
func detach(firstRun bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logFile, err := openLog()
	if err != nil {
		return err
	}
	defer logFile.Close()
	ready, report, err := os.Pipe()
	if err != nil {
		return err
	}
	defer ready.Close()
	cmd := exec.Command(self, "gui", "--foreground")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.ExtraFiles = []*os.File{report}
	cmd.Env = append(os.Environ(), envReady+"=1")
	if firstRun {
		cmd.Env = append(cmd.Env, envFirstRun+"=1")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	_ = report.Close()
	if err != nil {
		return err
	}
	line, readErr := bufio.NewReader(ready).ReadString('\n')
	line = strings.TrimSpace(line)
	switch {
	case line == "ready":
		return cmd.Process.Release()
	case line != "":
		return errors.New(line)
	case errors.Is(readErr, io.EOF):
		return fmt.Errorf("the GUI did not start: see %s", logFile.Name())
	}
	return readErr
}

func openLog() (*os.File, error) {
	path := filepath.Join(fleetpaths.Dir(), "logs", "gui.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Size() > maxLogSize {
		_ = os.Rename(path, path+".1")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// reporter tells the process that detached this one how the start went.
func reporter() func(line string) {
	if os.Getenv(envReady) != "1" {
		return func(string) {}
	}
	_ = os.Unsetenv(envReady)
	_ = os.Unsetenv(envFirstRun)
	syscall.CloseOnExec(3)
	f := os.NewFile(3, "ready")
	var once sync.Once
	return func(line string) {
		once.Do(func() {
			_, _ = fmt.Fprintln(f, strings.ReplaceAll(line, "\n", " "))
			_ = f.Close()
		})
	}
}

// ---- foreground -----------------------------------------------------------------

func serve(ctx context.Context, app, bin string, firstRun bool, target *desktopTarget) (err error) {
	report := reporter()
	defer func() {
		if err != nil {
			report(err.Error())
		}
	}()
	// The installed binary may be replaced while this one runs (an update).
	self, err := os.Executable()
	if err != nil {
		return err
	}
	lockFile, held, err := takeLock()
	if err != nil {
		return err
	}
	if held {
		return errors.New("the GUI is already running")
	}
	defer lockFile.Close()
	if err := lockFile.Truncate(0); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	logger := log.New(os.Stderr, "", log.LstdFlags)
	window := &window{}
	relaunch := false
	var firstAttach sync.Once
	b, err := bridge.New(bridge.Options{
		Logf:     logger.Printf,
		AppDir:   app,
		FirstRun: firstRun,
		Focus:    window.focus,
		Quit:     cancel,
		Relaunch: func() { relaunch = true; cancel() },
		Attached: func() {
			report("ready")
			if target != nil {
				firstAttach.Do(func() {
					go func() {
						if err := target.open(ctx); err != nil {
							logger.Printf("open desktop: %v", err)
						}
					}()
				})
			}
		},
	})
	if err != nil {
		return err
	}
	ln, err := b.Listen()
	if err != nil {
		return err
	}
	if err := writeRunning(lockFile, running{Addr: ln.Addr().String(), Token: b.Token()}); err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() { served <- b.Serve(ln) }()
	defer b.Close()

	ws := "ws://" + ln.Addr().String() + "/ws?token=" + url.QueryEscape(b.Token())
	ended, err := window.open(bin, app, ws)
	if err != nil {
		return fmt.Errorf("start Electron: %w", err)
	}
	timeout := time.AfterFunc(startTimeout, func() { report("the GUI's window did not open: see ~/.fleet/logs/gui.log") })
	defer timeout.Stop()
	select {
	case err = <-ended:
	case err = <-served:
		window.close(ended)
	case <-ctx.Done():
		window.close(ended)
	}
	if relaunch {
		b.Close()
		_ = lockFile.Close()
		return syscall.Exec(self, []string{self, "gui", "--foreground"}, os.Environ())
	}
	return err
}

// window is the Electron process.
type window struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func (w *window) open(bin, app, ws string) (<-chan error, error) {
	args := electron.SandboxArgs()
	if runtime.GOOS == "linux" && needsWaylandFlag() {
		args = append(args, "--ozone-platform=wayland")
	}
	cmd := exec.Command(bin, append(args, app)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(electronEnv(os.Environ()), "FLEET_GUI_WS="+ws, "FLEET_GUI_DIR="+dir())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.cmd, w.stdin = cmd, stdin
	w.mu.Unlock()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	return ended, nil
}

// Without a desktop session type Electron can pick XWayland even with a
// Wayland socket. GNOME Files can miss native drags across that boundary.
// Leave explicit desktop sessions and X11-only displays to Electron.
func needsWaylandFlag() bool {
	switch os.Getenv("XDG_SESSION_TYPE") {
	case "", "tty":
	default:
		return false
	}
	display := os.Getenv("WAYLAND_DISPLAY")
	if display == "" {
		return false
	}
	if !filepath.IsAbs(display) {
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if !filepath.IsAbs(dir) {
			return false
		}
		display = filepath.Join(dir, display)
	}
	info, err := os.Stat(display)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// electronEnv drops what would turn Electron into something else: a terminal
// inside an Electron editor exports both.
func electronEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "ELECTRON_RUN_AS_NODE=") || strings.HasPrefix(kv, "NODE_OPTIONS=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// focus raises the window.
func (w *window) focus() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stdin != nil {
		_, _ = io.WriteString(w.stdin, "focus\n")
	}
}

// close ends the Electron process: its stdin's end asks it to quit.
func (w *window) close(ended <-chan error) {
	w.mu.Lock()
	_ = w.stdin.Close()
	cmd := w.cmd
	w.mu.Unlock()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-ended
	}
}
