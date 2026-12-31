package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestXvncOptions(t *testing.T) {
	const node = "/dev/dri/renderD128"
	const help = "-rendernode PATH\n  SendPrimary    - Send the PRIMARY\n  SetPrimary     - Set the PRIMARY"
	for _, tc := range []struct {
		help, render string
		want         []string
	}{
		{help, node, []string{"-SetPrimary=0", "-SendPrimary=0", "-rendernode", node}},
		{help, "", []string{"-SetPrimary=0", "-SendPrimary=0"}},
		{"  SendPrimary    - Send the PRIMARY", node, []string{"-SendPrimary=0"}},
		{"", node, nil},
	} {
		if got := xvncOptions([]byte(tc.help), tc.render); !slices.Equal(got, tc.want) {
			t.Errorf("xvncOptions(%q, %q) = %q, want %q", tc.help, tc.render, got, tc.want)
		}
	}
}

func TestCinnamonRenderer(t *testing.T) {
	bin := t.TempDir()
	const stub = "#!/bin/sh\nprintf '%s' \"$COGL_DRIVER\"\n"
	if err := os.WriteFile(filepath.Join(bin, "cinnamon-session"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ node, driver, want string }{
		{"", "", "gles2"},
		{"/dev/dri/renderD128", "", ""},
		{"", "gl3", "gl3"},
	} {
		cmd := exec.Command("sh", "-c", cinnamonSetup)
		cmd.Env = []string{"PATH=" + bin, "FLEET_DESKTOP_RENDER_NODE=" + tc.node, "COGL_DRIVER=" + tc.driver}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != tc.want {
			t.Errorf("Cinnamon on %q with driver %q: got %q, %v, want %q", tc.node, tc.driver, out, err, tc.want)
		}
	}
}

func testDesktopID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func TestDesktopHelperArguments(t *testing.T) {
	id := testDesktopID()
	// Names are opaque display text, never interpreted as a path or command.
	name := "-- alice's ~/work & $(exit 1) 🖥"
	if !ValidID(id) || ValidateName(name) != nil {
		t.Fatal("valid request rejected")
	}
	for _, bad := range []string{"", strings.Repeat("A", 32), "../" + id[3:], id[1:], id + "0"} {
		if ValidID(bad) {
			t.Errorf("accepted invalid ID %q", bad)
		}
	}
	for _, bad := range []string{"  ", "a\nb", "a\x00b", "\x80", strings.Repeat("界", 65)} {
		if ValidateName(bad) == nil {
			t.Errorf("accepted invalid name %q", bad)
		}
	}
	if err := ValidateName(strings.Repeat("界", 64)); err != nil {
		t.Errorf("64 Unicode characters: %v", err)
	}
	for _, tt := range []struct {
		got  []string
		want []string
	}{
		{CreateArgs(id, "xfce", name), []string{"create", id, "xfce", name}},
		{ListArgs(), []string{"list"}},
		{RenameArgs(id, name), []string{"rename", id, name}},
		{AttachArgs(id), []string{"attach", id}},
		{PointerArgs(id), []string{"pointer", id}},
		{StopArgs(id), []string{"stop", id}},
		{ClipboardArgs(id, "set", 12), []string{"clipboard", id, "set", "12"}},
		{ClipboardArgs(id, "get", 0), []string{"clipboard", id, "get"}},
	} {
		want := append([]string{"/usr/bin/fleet", "desktop-helper"}, tt.want...)
		if !slices.Equal(tt.got, want) {
			t.Fatalf("got %q, want %q", tt.got, want)
		}
	}
	base := filepath.Join(t.TempDir(), "desktops")
	for _, args := range [][]string{{}, {"stop", "../"}, {"attach", id + "/x"}, {"create", id, "xfce;sh", ""}, {"rename", id, ""}} {
		if err := runHelper(t.Context(), base, args, nil, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatal("invalid request touched the registry")
	}
}

func TestDesktopRegistryConcurrentLaunches(t *testing.T) {
	base := filepath.Join(t.TempDir(), "desktops")
	const count = 10
	var wg sync.WaitGroup
	var entries [count]Session
	var leases [count]*os.File
	for i := range entries {
		wg.Go(func() {
			entries[i] = Session{ID: testDesktopID(), Environment: "xfce"}
			lease, err := reserve(base, &entries[i])
			if err != nil {
				t.Errorf("reserve: %v", err)
				return
			}
			leases[i] = lease
			t.Cleanup(func() { _ = lease.Close() })
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	// Starting sessions reserve names but must not be offered to viewers.
	if live, err := sessions(base, true); err != nil || len(live) != 0 {
		t.Fatalf("premature list: %v, %v", live, err)
	}
	for _, lease := range leases {
		if err := os.WriteFile(filepath.Join(lease.Name(), "ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	live, err := sessions(base, true)
	if err != nil || len(live) != count {
		t.Fatalf("list: %v, %v", live, err)
	}
	for n := 1; n <= count; n++ {
		if !slices.ContainsFunc(live, func(s Session) bool { return s.Name == fmt.Sprintf("xfce-%d", n) }) {
			t.Fatalf("auto-names: %+v", live)
		}
	}
	if _, err := reserve(base, &Session{ID: testDesktopID(), Name: entries[0].Name, Environment: "mate"}); helperStatus(err) != ExitDuplicate {
		t.Fatalf("duplicate: %v", err)
	}
	id := entries[0].ID
	if _, err := rename(base, id, entries[1].Name); helperStatus(err) != ExitDuplicate {
		t.Fatalf("rename onto another session: %v", err)
	}
	want := Session{ID: id, Name: "-- renamed desktop ✓", Environment: "xfce"}
	if got, err := rename(base, id, want.Name); err != nil || got != want {
		t.Fatalf("rename: %+v, %v", got, err)
	}
	var out bytes.Buffer
	if err := runHelper(t.Context(), base, []string{"list"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &live); err != nil || !slices.Contains(live, want) {
		t.Fatalf("rediscovery: %s, %v", out.String(), err)
	}
	// A process killed without cleanup loses its directory lock.
	_ = leases[0].Close()
	if got, err := sessions(base, true); err != nil || len(got) != count-1 || slices.Contains(got, want) {
		t.Fatalf("stale session: %v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(base, id)); !os.IsNotExist(err) {
		t.Fatal("stale profile not removed")
	}
	if _, err := rename(base, id, "gone"); helperStatus(err) != ExitNotFound {
		t.Fatalf("stale rename: %v", err)
	}
}

func TestDesktopRegistryRefusesUntrustedPaths(t *testing.T) {
	base := filepath.Join(t.TempDir(), "desktops")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := t.TempDir()
	id := testDesktopID()
	if err := os.Symlink(victim, filepath.Join(base, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions(base, true); err != nil {
		t.Fatal(err)
	}
	if err := connect(t.Context(), base, id, true, nil, nil); !errors.Is(err, errMissing) {
		t.Fatalf("symlinked target: %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("stale cleanup followed a symlink")
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve(base, &Session{ID: testDesktopID(), Environment: "mate"}); err == nil {
		t.Fatal("accepted unprotected directory")
	}
}

func TestDesktopDisplayReservation(t *testing.T) {
	tmp, err := os.MkdirTemp("/tmp", "xdisp-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	sockets := filepath.Join(tmp, ".X11-unix")
	if err := os.Mkdir(sockets, 0o700); err != nil {
		t.Fatal(err)
	}
	// Xwayland may own only a filesystem or abstract socket while an
	// X server that is still starting may have only published its lock.
	for _, address := range []string{filepath.Join(sockets, "X0"), "@" + filepath.Join(sockets, "X1")} {
		listener, err := net.Listen("unix", address)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
	}
	if err := os.WriteFile(filepath.Join(tmp, ".X2-lock"), []byte("other"), 0o444); err != nil {
		t.Fatal(err)
	}
	var numbers [8]int
	var dirs [8]string
	var wg sync.WaitGroup
	for i := range numbers {
		dirs[i] = filepath.Join(tmp, testDesktopID())
		if err := os.Mkdir(dirs[i], 0o700); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			n, err := reserveDisplay(dirs[i], tmp)
			if err != nil {
				t.Errorf("reserving display: %v", err)
			}
			numbers[i] = n
		})
	}
	wg.Wait()
	for i, n := range numbers {
		if n < 3 || slices.Contains(numbers[:i], n) {
			t.Fatalf("reused a live display: %v", numbers)
		}
		name := fmt.Sprintf("X%d", n)
		listener, err := net.Listen("unix", filepath.Join(sockets, name))
		if err != nil {
			t.Fatal(err)
		}
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		if !rememberSocket(dirs[i], tmp, name) {
			t.Fatal("could not record the Xvnc socket")
		}
		// An abrupt stop closes the listener but leaves the path behind.
		_ = listener.Close()
	}
	// Simulate another server reclaiming one display before stale cleanup.
	replacement := filepath.Join(tmp, fmt.Sprintf(".X%d-lock", numbers[0]))
	if err := os.Remove(replacement); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("new"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		removeDisplayLocks(dir, tmp)
	}
	locks, err := filepath.Glob(filepath.Join(tmp, ".X*-lock"))
	if err != nil || len(locks) != 2 || !slices.Contains(locks, replacement) || !slices.Contains(locks, filepath.Join(tmp, ".X2-lock")) {
		t.Fatalf("incorrect locks after cleanup: %v, %v", locks, err)
	}
	for i, n := range numbers {
		_, err := os.Lstat(filepath.Join(sockets, fmt.Sprintf("X%d", n)))
		if (i == 0 && err != nil) || (i != 0 && !os.IsNotExist(err)) {
			t.Fatalf("socket %d after stale cleanup: %v", n, err)
		}
	}
}

func TestDesktopNestedDisplayCleanup(t *testing.T) {
	tmp := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmp, ".X11-unix"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Model a compositor in our Linux session and a second, unrelated
	// desktop. Keep both alive until the lock snapshot is complete.
	childPID := func(separate bool) int {
		cmd := exec.CommandContext(t.Context(), "sleep", "30")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: separate}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		return cmd.Process.Pid
	}
	sid, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	listen := func(socket string) {
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		_ = listener.Close()
	}
	child := childPID(false)
	for i, pid := range []int{child, child, child, childPID(true), sid} {
		listen(filepath.Join(tmp, ".X11-unix", fmt.Sprintf("X%d", i)))
		if err := os.WriteFile(filepath.Join(tmp, fmt.Sprintf(".X%d-lock", i)), fmt.Appendf(nil, "%10d\n", pid), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(tmp, ".X11-unix", "X0_")
	listen(extra)
	rememberNestedDisplays(dir, tmp, sid)
	if locks, err := filepath.Glob(filepath.Join(dir, ".X*-lock")); err != nil || len(locks) != 3 {
		t.Fatalf("unexpected display ownership: %+v, %v", locks, err)
	}
	// A server that replaced either the socket or the lock retains both.
	socket := filepath.Join(tmp, ".X11-unix", "X1")
	lock := filepath.Join(tmp, ".X2-lock")
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	listen(socket)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, []byte("other"), 0o400); err != nil {
		t.Fatal(err)
	}
	removeDisplayLocks(dir, tmp)
	if _, err := os.Lstat(extra); !os.IsNotExist(err) {
		t.Fatalf("extra socket after cleanup: %v", err)
	}
	for i := range 5 {
		for _, path := range []string{fmt.Sprintf(".X%d-lock", i), fmt.Sprintf(".X11-unix/X%d", i)} {
			_, err := os.Lstat(filepath.Join(tmp, path))
			if (i == 0 && !os.IsNotExist(err)) || (i != 0 && err != nil) {
				t.Fatalf("%s after cleanup: %v", path, err)
			}
		}
	}
}

func TestDesktopProfileIsolation(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/host")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/999")
	t.Setenv("XDG_CONFIG_HOME", "/host/config")
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "other-session")
	t.Setenv("TMPDIR", t.TempDir())
	for _, environment := range []string{"xfce", "kde", "mate", "lxqt", "cinnamon", "gnome", "hyprland"} {
		dir := filepath.Join(t.TempDir(), testDesktopID())
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { removeSessionDir(dir) })
		env, err := profile(dir, environment)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, v := range env {
			k, value, _ := strings.Cut(v, "=")
			got[k] = value
		}
		if got["HOME"] != os.Getenv("HOME") || got["XAUTHORITY"] != filepath.Join(dir, "Xauthority") {
			t.Fatalf("%s: wrong home or cookie", environment)
		}
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "HYPRLAND_INSTANCE_SIGNATURE"} {
			if _, exists := got[k]; exists {
				t.Errorf("%s: leaked %s", environment, k)
			}
		}
		if len(got["XDG_RUNTIME_DIR"]) > 24 {
			t.Errorf("%s: runtime path too long for nested compositor sockets", environment)
		}
		for _, key := range []string{"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "TMPDIR"} {
			actual, err := filepath.EvalSymlinks(got[key])
			if err != nil || filepath.Dir(actual) != dir {
				t.Errorf("%s: %s is outside private profile: %v", environment, key, err)
			}
		}
	}
}

func TestDesktopAttachDuplex(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "rfb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	s := Session{ID: testDesktopID(), Environment: "kde"}
	lease, err := reserve(base, &s)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	listener, err := net.Listen("unix", filepath.Join(lease.Name(), "rfb.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, helper := net.Pipe()
	defer client.Close()
	defer helper.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	ended := make(chan error, 1)
	go func() { ended <- connect(ctx, base, s.ID, false, helper, helper) }()
	_ = listener.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second))
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	for _, c := range []struct{ from, to net.Conn }{{peer, client}, {client, peer}} {
		request := []byte{0, 1, 2, 0xff, 0x80, '\n'}
		if _, err := c.from.Write(request); err != nil {
			t.Fatal(err)
		}
		response := make([]byte, len(request))
		if _, err := io.ReadFull(c.to, response); err != nil || !bytes.Equal(response, request) {
			t.Fatalf("relay %x, %v", response, err)
		}
	}
	_ = client.Close()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("viewer disconnect did not close the relay")
	}
	if live, err := sessions(base, false); err != nil || !slices.Equal(live, []Session{s}) {
		t.Fatalf("disconnect ended the desktop: %v, %v", live, err)
	}
}
