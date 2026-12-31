package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed scripts/plasma.sh
var plasmaSetup string

//go:embed scripts/cinnamon.sh
var cinnamonSetup string

//go:embed scripts/xfce.sh
var xfceSetup string

func (p *processes) startDesktop(ctx context.Context, dir, environment string) error {
	env, err := profile(dir, environment)
	if err != nil {
		return err
	}
	node := renderNode()
	if node != "" {
		env = append(env, "FLEET_DESKTOP_RENDER_NODE="+node)
	}
	display, err := p.startX(ctx, dir, node, env)
	if err != nil {
		return err
	}
	env = append(env, "DISPLAY="+display)

	// TigerVNC versions that need a separate clipboard owner ship this
	// program. On newer versions it may immediately exit.
	if clipboard := executable("tigervncconfig", "vncconfig"); clipboard != "" {
		cmd := exec.Command(clipboard, "-nowin")
		cmd.Env = env
		_ = p.start(cmd, nil)
	}
	argv, nested := desktopCommand(environment)
	if len(argv) == 0 {
		return errors.New("no launch command for " + environment)
	}
	if environment == "kde" {
		argv = append([]string{"sh", "-c", plasmaSetup, "fleet-plasma"}, argv...)
	}
	cmd := exec.Command("dbus-run-session", append([]string{"--"}, argv...)...)
	cmd.Env = env
	if nested {
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		defer r.Close()
		cmd.Stdin, p.shutdown = r, w
	}
	if err := p.start(cmd, &p.session); err != nil {
		return fmt.Errorf("launching %s: %w", environment, err)
	}
	// A listening RFB socket alone could still be a blank screen. Wait for
	// the window manager or for the nested compositor's readiness probe.
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		if _, err := p.reap(); err != nil {
			return fmt.Errorf("starting %s: %w", environment, err)
		}
		if nested {
			if _, err := os.Stat(filepath.Join(dir, "run", "fleet-desktop-ready")); err == nil {
				return nil
			}
		} else {
			probe := exec.CommandContext(ctx, "xprop", "-root", "_NET_SUPPORTING_WM_CHECK")
			probe.Env = env
			if out, err := probe.Output(); err == nil && bytes.Contains(out, []byte("0x")) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s desktop: %w", environment, ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func desktopCommand(environment string) ([]string, bool) {
	switch environment {
	case "xfce":
		return []string{"sh", "-c", xfceSetup, "fleet-xfce"}, false
	case "kde":
		if executable("startplasma-x11") != "" && executable("kwin_x11") != "" {
			return []string{"startplasma-x11"}, false
		}
		fallthrough
	case "gnome", "hyprland":
		return waylandCommand(environment), true
	case "mate":
		return []string{"mate-session"}, false
	case "lxqt":
		return []string{"startlxqt"}, false
	case "cinnamon":
		return []string{"sh", "-c", cinnamonSetup, "fleet-cinnamon"}, false
	default:
		return nil, false
	}
}

func executable(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// Keep HOME and the workspace, but give each session its own desktop settings,
// application caches, runtime sockets and session bus. In particular, never
// accidentally connect to a host display mounted in a devcontainer.
func profile(dir, environment string) ([]string, error) {
	if err := os.Symlink(dir, shortPath(dir)); err != nil {
		return nil, fmt.Errorf("creating desktop runtime path: %w", err)
	}
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "DISPLAY", "XAUTHORITY", "ICEAUTHORITY", "SESSION_MANAGER", "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "TMPDIR",
			"DBUS_SESSION_BUS_ADDRESS", "DBUS_STARTER_ADDRESS", "DBUS_STARTER_BUS_TYPE",
			"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
			"XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP", "XDG_SESSION_ID", "XDG_SESSION_TYPE",
			"DESKTOP_SESSION", "DESKTOP_STARTUP_ID", "GDK_BACKEND", "QT_QPA_PLATFORM", "KDE_FULL_SESSION",
			"HYPRLAND_INSTANCE_SIGNATURE", "SWAYSOCK", "FLEET_DESKTOP_RENDER_NODE":
			continue
		}
		env = append(env, entry)
	}
	for k, folder := range map[string]string{
		"XDG_RUNTIME_DIR": "run", "XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache",
		"XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data", "TMPDIR": "tmp",
	} {
		path := filepath.Join(dir, folder)
		if err := os.Mkdir(path, 0o700); err != nil {
			return nil, err
		}
		if k == "XDG_RUNTIME_DIR" || k == "TMPDIR" {
			path = filepath.Join(shortPath(dir), folder)
		}
		env = append(env, k+"="+path)
	}
	env = append(env, "XDG_SESSION_TYPE=x11", "XAUTHORITY="+filepath.Join(dir, "Xauthority"),
		"ICEAUTHORITY="+filepath.Join(dir, "ICEauthority"))
	config := func(path, data string) error {
		path = filepath.Join(dir, "config", path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(data), 0o600)
	}
	// Minimal images often have no locale. xterm in the default POSIX
	// character set replaces pasted Unicode with ASCII placeholders.
	if os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" && os.Getenv("LANG") == "" {
		env = append(env, "LC_CTYPE=C.UTF-8")
	}
	// Stock xterm sends a literal Control-V for Ctrl+Shift+V. Give the
	// session's xterm the usual terminal clipboard shortcuts without
	// changing Ctrl+C / Ctrl+V or an explicit X resource profile.
	if os.Getenv("XENVIRONMENT") == "" {
		const resources = `XTerm*VT100.Translations: #override \n\
 Ctrl Shift <Key>v: insert-selection(CLIPBOARD) \n\
 Ctrl Shift <Key>c: copy-selection(CLIPBOARD)
`
		if err := config("Xdefaults", resources); err != nil {
			return nil, err
		}
		env = append(env, "XENVIRONMENT="+filepath.Join(dir, "config", "Xdefaults"))
	}
	switch environment {
	case "xfce":
		// Fedora's XFCE agent opens a modal error on every login when
		// there is no system bus to provide PolicyKit.
		if _, err := os.Stat("/run/dbus/system_bus_socket"); os.IsNotExist(err) && os.Getenv("DBUS_SYSTEM_BUS_ADDRESS") == "" {
			if err := config("autostart/xfce-polkit.desktop", "[Desktop Entry]\nType=Application\nHidden=true\n"); err != nil {
				return nil, err
			}
		}
	case "kde":
		// Use Plasma's own session launcher. A systemd user manager is
		// usually absent, and its services would be shared across sessions.
		if err := config("startkderc", "[General]\nsystemdBoot=false\n"); err != nil {
			return nil, err
		}
		// Container users commonly have no login password. Fleet handles
		// access to this desktop, which must still be usable after idle.
		if err := config("kscreenlockerrc", "[Daemon]\nAutolock=false\nLockOnResume=false\n"); err != nil {
			return nil, err
		}
	case "lxqt":
		if err := config("lxqt/session.conf", "[General]\nwindow_manager=openbox\n"); err != nil {
			return nil, err
		}
		// Keep PCManFM from populating the shared ~/Desktop with
		// LXQt-specific launchers that appear in all other sessions.
		const path = "pcmanfm-qt/lxqt/settings.conf"
		if defaults, err := os.ReadFile("/usr/share/" + path); err == nil {
			lines := strings.Split(string(defaults), "\n")
			for i, line := range lines {
				if strings.HasPrefix(line, "DesktopShortcuts=") {
					lines[i] = "DesktopShortcuts="
				}
			}
			if err := config(path, strings.Join(lines, "\n")); err != nil {
				return nil, err
			}
		}
	case "cinnamon":
		env = append(env, "XDG_CURRENT_DESKTOP=X-Cinnamon", "XDG_SESSION_DESKTOP=cinnamon", "DESKTOP_SESSION=cinnamon")
	}
	return env, nil
}

func renderNode() string {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	for _, path := range nodes {
		if st, err := os.Stat(path); err == nil && st.Mode()&os.ModeCharDevice != 0 &&
			unix.Access(path, unix.R_OK|unix.W_OK) == nil {
			return path
		}
	}
	return ""
}

// Xvnc's automatic -displayfd allocation only inspects abstract sockets. A
// nested Xwayland can hold just the filesystem socket, which Xvnc would then
// unlink. Conversely Hyprland selects a display by its lock alone. Reserve a
// standard X lock before either can start, using link for atomic exclusion
// between concurrent creates (even across users). The supervisor owns the
// lock until every descendant has stopped.
func reserveDisplay(dir, tmp string) (int, error) {
	for n := 0; ; n++ {
		socket := filepath.Join(tmp, ".X11-unix", fmt.Sprintf("X%d", n))
		if _, err := os.Lstat(socket); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return 0, err
		}
		name := fmt.Sprintf(".X%d-lock", n)
		lock := filepath.Join(dir, name)
		if err := os.WriteFile(lock, fmt.Appendf(nil, "%10d\n", os.Getpid()), 0o444); err != nil {
			return 0, err
		}
		if err := os.Link(lock, filepath.Join(tmp, name)); err != nil {
			_ = os.Remove(lock)
			if os.IsExist(err) {
				continue
			}
			return 0, fmt.Errorf("reserving X display %d: %w", n, err)
		}
		// A server may have only an abstract socket. Briefly bind it
		// ourselves to test for a conflict without sending it a connection.
		probe, err := net.Listen("unix", "@"+socket)
		if err == nil {
			_ = probe.Close()
			return n, nil
		}
		removeDisplayLocks(dir, tmp)
		_ = os.Remove(lock)
		if !errors.Is(err, unix.EADDRINUSE) {
			return 0, err
		}
	}
}

// Keep private hardlinks so a later registry scan can still prove which
// X11 files belong to us after an abrupt container stop. Holding a reference
// also prevents inode reuse. Never unlink another server's replacement.
func removeDisplayLocks(dir, tmp string) {
	locks, _ := filepath.Glob(filepath.Join(dir, ".X[0-9]*-lock"))
display:
	for _, lock := range locks {
		name := strings.TrimSuffix(filepath.Base(lock)[1:], "-lock")
		if _, err := strconv.Atoi(name[1:]); err != nil {
			continue
		}
		public := filepath.Join(tmp, filepath.Base(lock))
		own, _ := os.Lstat(lock)
		other, _ := os.Lstat(public)
		if own == nil || !own.Mode().IsRegular() || !os.SameFile(own, other) {
			continue
		}
		// Some Hyprland versions also listen on a second Xn_ socket.
		var sockets []string
		for _, suffix := range []string{"", "_"} {
			private, _ := os.Lstat(filepath.Join(dir, "."+name+suffix))
			if private == nil || private.Mode()&os.ModeSocket == 0 {
				continue
			}
			socket := filepath.Join(tmp, ".X11-unix", name+suffix)
			if current, err := os.Lstat(socket); err == nil {
				if !os.SameFile(private, current) {
					continue display
				}
				sockets = append(sockets, socket)
			}
		}
		for _, socket := range sockets {
			_ = os.Remove(socket)
		}
		_ = os.Remove(public)
	}
}

// Record only files that belong to this user and were not replaced between
// inspection and linking. A separately mounted X11 directory may not permit
// hardlinks. In that case leave cleanup to the display server itself.
func rememberDisplayFile(public, private string, original os.FileInfo) bool {
	if original == nil || os.Link(public, private) != nil {
		return false
	}
	if info, err := os.Lstat(private); err != nil || !os.SameFile(original, info) {
		_ = os.Remove(private)
		return false
	}
	return true
}

func displayFile(path string, kind os.FileMode) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Type() != kind || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return nil
	}
	return info
}

func rememberSocket(dir, tmp, name string) bool {
	socket := filepath.Join(tmp, ".X11-unix", name)
	return rememberDisplayFile(socket, filepath.Join(dir, "."+name), displayFile(socket, os.ModeSocket))
}

// sessionXDisplay only accepts a local display number from this session,
// never a hostname, a path, or a display inherited from the helper.
func sessionXDisplay(dir, tmp string) (string, error) {
	path := filepath.Join(dir, "display")
	var display string
	if info := displayFile(path, 0); info != nil && info.Size() <= 11 {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		display = string(data)
	} else if _, err := os.Lstat(path); os.IsNotExist(err) {
		// Older sessions recorded the display's socket but not its number.
		display = linkedDisplay(dir, tmp, 0)
		if display == "" {
			return "", os.ErrNotExist
		}
	} else {
		return "", errors.New("invalid desktop display file")
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(display, ":"), 10, 31)
	if err != nil || display != ":"+strconv.FormatUint(n, 10) {
		return "", errors.New("invalid desktop display")
	}
	return display, nil
}

// Only consider sockets recorded by this session's supervisor and still
// linked to the same public socket. Mutter reserves its public Xwayland
// display first, then a private one, starting at :1024 under RUNNING_UNDER_GDM.
func linkedDisplay(dir, tmp string, minNumber int) string {
	paths, _ := filepath.Glob(filepath.Join(dir, ".X[0-9]*"))
	best := -1
	for _, path := range paths {
		name := filepath.Base(path)[1:]
		n, err := strconv.Atoi(name[1:])
		if err != nil || n < minNumber || (best >= 0 && n >= best) {
			continue
		}
		private := displayFile(path, os.ModeSocket)
		if private != nil && os.SameFile(private, displayFile(filepath.Join(tmp, ".X11-unix", name), os.ModeSocket)) {
			best = n
		}
	}
	if best < 0 {
		return ""
	}
	return ":" + strconv.Itoa(best)
}

// Some compositors can crash on shutdown (notably GNOME Shell 49 during
// login). Record their Xwayland sockets while the compositor is alive and
// belongs to this supervisor's Linux session. Never signal a PID from disk.
func rememberNestedDisplays(dir, tmp string, sid int) {
	locks, _ := filepath.Glob(filepath.Join(tmp, ".X[0-9]*-lock"))
	for _, lock := range locks {
		name := strings.TrimSuffix(filepath.Base(lock)[1:], "-lock")
		if _, err := strconv.Atoi(name[1:]); err != nil {
			continue
		}
		info := displayFile(lock, 0)
		if info == nil || info.Size() != 11 {
			continue
		}
		f, err := os.OpenFile(lock, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		var raw [11]byte
		_, err = f.ReadAt(raw[:], 0)
		_ = f.Close()
		pid, _ := strconv.Atoi(strings.TrimSpace(string(raw[:])))
		if err != nil || pid <= 1 || pid == sid {
			continue
		}
		if session, err := unix.Getsid(pid); err != nil || session != sid {
			continue
		}
		private := filepath.Join(dir, filepath.Base(lock))
		if rememberDisplayFile(lock, private, info) {
			if !rememberSocket(dir, tmp, name) {
				_ = os.Remove(private)
				continue
			}
			rememberSocket(dir, tmp, name+"_")
		}
	}
}

// Keep VNC clipboard traffic separate from the X11 PRIMARY selection.
// Setting PRIMARY can clear the text an application is about to replace.
// Older versions of TigerVNC don't support all of these options.
func xvncOptions(help []byte, node string) []string {
	var args []string
	for _, option := range []string{"SetPrimary", "SendPrimary"} {
		if bytes.Contains(help, []byte(option)) {
			args = append(args, "-"+option+"=0")
		}
	}
	if node != "" && bytes.Contains(help, []byte("-rendernode")) {
		args = append(args, "-rendernode", node)
	}
	return args
}

const xauthorityHeader = "\xff\xff\x00\x00\x00\x00\x00\x12MIT-MAGIC-COOKIE-1\x00\x10"

func (p *processes) startX(ctx context.Context, dir, node string, env []string) (string, error) {
	bin := executable("Xtigervnc", "Xvnc")
	if bin == "" {
		return "", errors.New("TigerVNC server is missing")
	}
	number, err := reserveDisplay(dir, "/tmp")
	if err != nil {
		return "", err
	}
	display := fmt.Sprintf(":%d", number)
	// A private Xauthority with one MIT cookie. FamilyWild and an empty
	// display field work with both the abstract and filesystem socket.
	auth := filepath.Join(dir, "Xauthority")
	record := append([]byte(xauthorityHeader), make([]byte, 16)...)
	_, _ = rand.Read(record[len(record)-16:])
	if err := os.WriteFile(auth, record, 0o600); err != nil {
		return "", err
	}
	socket := filepath.Join(dir, "rfb.sock")
	// The only RFB endpoint is an owner-only socket inside a private
	// directory. X clients additionally require the per-display cookie.
	args := []string{display, "-displayfd", "3", "-auth", auth, "-nolisten", "tcp", "-noreset",
		"-geometry", "1440x900", "-depth", "24", "-rfbport", "-1", "-rfbunixpath", socket,
		"-rfbunixmode", "0600", "-SecurityTypes", "None", "-AlwaysShared"}
	help, _ := exec.CommandContext(ctx, bin, "-help").CombinedOutput()
	args = append(args, xvncOptions(help, node)...)
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer r.Close()
	cmd := exec.Command(bin, args...)
	cmd.ExtraFiles = []*os.File{w}
	cmd.Env = env
	err = p.start(cmd, &p.display)
	_ = w.Close()
	if err != nil {
		return "", err
	}
	_ = r.SetReadDeadline(time.Now().Add(15 * time.Second))
	defer context.AfterFunc(ctx, func() { _ = r.Close() })()
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("waiting for TigerVNC: %w", err)
	}
	if strings.TrimSpace(line) != strconv.Itoa(number) {
		return "", errors.New("TigerVNC returned an invalid display")
	}
	if st, err := os.Lstat(socket); err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm()&0o077 != 0 {
		return "", errors.New("TigerVNC did not create a private RFB socket")
	}
	rememberSocket(dir, "/tmp", fmt.Sprintf("X%d", number))
	// A nested compositor may add several Xwayland displays. The
	// clipboard helper needs the one belonging to TigerVNC.
	if err := os.WriteFile(filepath.Join(dir, "display"), []byte(display), 0o600); err != nil {
		return "", fmt.Errorf("recording desktop display: %w", err)
	}
	return display, nil
}
