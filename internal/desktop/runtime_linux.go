package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

var (
	errMissing              = errors.New("desktop session no longer running")
	errTaken                = errors.New("desktop session already exists")
	errClipboardUnsupported = errors.New("use the viewer clipboard for this desktop")
)

// RunHelper implements the in-instance end of the desktop protocol. The
// registry is on the instance's local temporary filesystem, never a shared
// workspace or a home mount that could refer to a different instance.
func RunHelper(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	base := fmt.Sprintf("/tmp/fleet-desktops-%d", os.Getuid())
	err := runHelper(ctx, base, args, stdin, stdout)
	if err != nil {
		fmt.Fprintln(stderr, err)
	}
	return helperStatus(err)
}

func helperStatus(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errMissing):
		return ExitNotFound
	case errors.Is(err, errTaken):
		return ExitDuplicate
	case errors.Is(err, errClipboardUnsupported):
		return ExitClipboardFallback
	default:
		return 1
	}
}

func runHelper(ctx context.Context, base string, args []string, in io.Reader, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		live, err := sessions(base, true)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(live)
	case len(args) < 2 || !ValidID(args[1]):
		return errors.New("invalid desktop session ID")
	case len(args) == 4 && (args[0] == "create" || args[0] == "supervise"):
		s := Session{ID: args[1], Environment: args[2], Name: strings.TrimSpace(args[3])}
		if !ValidEnvironment(s.Environment) {
			return errors.New("unknown desktop environment")
		}
		if s.Name != "" {
			if err := ValidateName(s.Name); err != nil {
				return err
			}
		}
		if args[0] == "supervise" {
			return supervise(ctx, base, s)
		}
		ready, err := launch(ctx, s)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(ready)
	case len(args) == 3 && args[0] == "rename":
		s, err := rename(base, args[1], strings.TrimSpace(args[2]))
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(s)
	case len(args) == 2 && (args[0] == "stop" || args[0] == "attach"):
		return connect(ctx, base, args[1], args[0] == "stop", in, out)
	case len(args) == 2 && args[0] == "pointer":
		return servePointer(ctx, base, args[1], in, out)
	case len(args) == 2 && args[0] == "clipboard-stream":
		return serveClipboard(ctx, base, args[1], in, out)
	case len(args) == 3 && args[0] == "clipboard" && args[2] == "get":
		return desktopClipboard(ctx, base, args[1], "get", 0, in, out)
	case len(args) == 4 && args[0] == "clipboard" && args[2] == "set":
		size, err := strconv.ParseUint(args[3], 10, 32)
		if err != nil || size > MaxClipboardBytes {
			return errors.New("invalid desktop clipboard byte count")
		}
		return desktopClipboard(ctx, base, args[1], "set", int(size), in, out)
	default:
		return errors.New("invalid desktop helper request")
	}
}

// The parent directory lock serializes name assignment, rename and registry
// scans. A supervisor holds its session directory's lock for its entire life.
// This also works across daemon restarts and cannot be fooled by PID reuse.
func lockDir(path string, flags int) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil {
		if int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
			err = fmt.Errorf("desktop directory %s must be owned by the session user and private", path)
		} else {
			err = unix.Flock(fd, unix.LOCK_EX|flags)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func sessions(base string, onlyReady bool) ([]Session, error) {
	lock, err := lockDir(base, 0)
	if errors.Is(err, os.ErrNotExist) {
		return []Session{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return scan(lock, onlyReady)
}

func liveSession(base, id string) (Session, error) {
	live, err := sessions(base, true)
	if err != nil {
		return Session{}, err
	}
	for _, s := range live {
		if s.ID == id {
			return s, nil
		}
	}
	return Session{}, errMissing
}

// Hyprland can add over 80 bytes of its own to an XDG_RUNTIME_DIR socket
// path. Keep the runtime directory itself private and real (Qt checks this),
// shortening only its parent with an atomically created link in sticky /tmp.
func shortPath(dir string) string {
	digest := sha256.Sum256([]byte(dir))
	return "/tmp/fd-" + base64.RawURLEncoding.EncodeToString(digest[:9])
}

func removeSessionDir(dir string) {
	removeDisplayLocks(dir, "/tmp")
	path := shortPath(dir)
	if target, err := os.Readlink(path); err == nil && target == dir {
		_ = os.Remove(path)
	}
	_ = os.RemoveAll(dir)
}

// scan runs with the registry locked. In-flight sessions reserve names but
// are only shown to clients once the display and desktop shell are ready.
func scan(lock *os.File, onlyReady bool) ([]Session, error) {
	dirs, err := os.ReadDir(lock.Name())
	if err != nil {
		return nil, err
	}
	live := make([]Session, 0, len(dirs))
	for _, entry := range dirs {
		if !entry.IsDir() || !ValidID(entry.Name()) {
			continue
		}
		dir := filepath.Join(lock.Name(), entry.Name())
		lease, err := lockDir(dir, unix.LOCK_NB)
		if err == nil {
			// The container restarted or the supervisor was killed.
			removeSessionDir(dir)
			_ = lease.Close()
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, err
		}
		if onlyReady {
			if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
				continue
			}
		}
		var s Session
		data, err := os.ReadFile(filepath.Join(dir, "session.json"))
		if err != nil || json.Unmarshal(data, &s) != nil || s.ID != entry.Name() ||
			!ValidEnvironment(s.Environment) || ValidateName(s.Name) != nil {
			continue
		}
		live = append(live, s)
	}
	slices.SortFunc(live, func(a, b Session) int { return strings.Compare(a.Name, b.Name) })
	return live, nil
}

func saveSession(base string, s Session) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(base, s.ID, "session.json"), data, 0o600)
}

func reserve(base string, s *Session) (*os.File, error) {
	if err := os.Mkdir(base, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	lock, err := lockDir(base, 0)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	live, err := scan(lock, false)
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool, len(live))
	for _, other := range live {
		if other.ID == s.ID || other.Name == s.Name {
			return nil, fmt.Errorf("%w: %s", errTaken, other.Name)
		}
		used[other.Name] = true
	}
	for n := 1; s.Name == "" || used[s.Name]; n++ {
		s.Name = fmt.Sprintf("%s-%d", s.Environment, n)
	}
	dir := filepath.Join(base, s.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	lease, err := lockDir(dir, unix.LOCK_NB)
	if err != nil {
		return nil, err
	}
	if err := saveSession(base, *s); err != nil {
		_ = lease.Close()
		return nil, err
	}
	return lease, nil
}

func rename(base, id, name string) (Session, error) {
	if err := ValidateName(name); err != nil {
		return Session{}, err
	}
	lock, err := lockDir(base, 0)
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, errMissing
	}
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	live, err := scan(lock, false)
	if err != nil {
		return Session{}, err
	}
	var target Session
	for _, s := range live {
		if s.ID == id {
			target = s
		} else if s.Name == name {
			return Session{}, fmt.Errorf("%w: %s", errTaken, name)
		}
	}
	if target.ID == "" {
		return Session{}, errMissing
	}
	target.Name = name
	return target, saveSession(base, target)
}

// connect is either a raw RFB connection or a shutdown request. No address,
// port or command comes from the caller. The stop socket acknowledges only
// after the supervisor has reaped the desktop and released its name.
func connect(ctx context.Context, base, id string, stop bool, in io.Reader, out io.Writer) error {
	lock, err := lockDir(base, 0)
	if errors.Is(err, os.ErrNotExist) {
		return errMissing
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(base, id)
	lease, err := lockDir(dir, unix.LOCK_NB)
	if err == nil {
		_ = lease.Close()
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		_ = lock.Close()
		return errMissing
	}
	socket := "rfb.sock"
	if stop {
		socket = "stop.sock"
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "unix", filepath.Join(dir, socket))
	_ = lock.Close()
	if err != nil {
		return fmt.Errorf("%w: %v", errMissing, err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if stop {
		_ = conn.SetReadDeadline(time.Now().Add(12 * time.Second))
		if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
			return fmt.Errorf("waiting for desktop to stop: %w", err)
		}
		return nil
	}
	go func() {
		_, _ = io.Copy(conn, in)
		_ = conn.Close()
	}()
	_, err = io.Copy(out, conn)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
