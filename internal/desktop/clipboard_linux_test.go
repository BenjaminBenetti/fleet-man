package desktop

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestX11Clipboard(t *testing.T) {
	b := newInstallBox(t)
	b.fake("xclip", `[ "$DISPLAY" = ":71" ] || exit 2
[ -z "$WAYLAND_DISPLAY$WAYLAND_SOCKET$DBUS_SESSION_BUS_ADDRESS$XDG_RUNTIME_DIR" ] || exit 3
case "$*" in
  "-selection clipboard -target UTF8_STRING -in") cat >"$XAUTHORITY.clip" ;;
  "-selection clipboard -target TARGETS -out")
    if [ ! -f "$XAUTHORITY.clip" ]; then
      echo 'Error: target TARGETS not available' >&2; exit 1
    fi
    if [ -e "$XAUTHORITY.target" ]; then cat "$XAUTHORITY.target"; else echo UTF8_STRING; fi ;;
  "-selection clipboard -target UTF8_STRING -out"|"-selection clipboard -target text/plain;charset=UTF-8 -out") cat "$XAUTHORITY.clip" ;;
  *) exit 4 ;;
esac`)
	t.Setenv("PATH", b.bin)
	t.Setenv("WAYLAND_DISPLAY", "foreign")
	t.Setenv("WAYLAND_SOCKET", "999")
	t.Setenv("DISPLAY", ":52")
	t.Setenv("XAUTHORITY", filepath.Join(b.dir, "foreign"))
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "foreign")
	base := filepath.Join(b.dir, "sessions")
	s := Session{ID: testDesktopID(), Environment: "gnome"}
	lease, err := reserve(base, &s)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	dir := lease.Name()
	for name, value := range map[string]string{"ready": "", "display": ":71"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var result bytes.Buffer
	command := func(action, text string) error {
		result.Reset()
		return runHelper(t.Context(), base, ClipboardArgs(s.ID, action, len(text))[2:], strings.NewReader(text), &result)
	}
	if err := command("get", ""); err != nil || result.Len() != 0 {
		t.Fatalf("empty clipboard: %q, %v", &result, err)
	}
	// A legacy supervisor has no private clipboard listener.
	value := "quoted '\" $HOME 世界 🔬\r\n"
	if err := command("set", value); err != nil {
		t.Fatal(err)
	}
	if got := b.read(filepath.Join("sessions", s.ID, "Xauthority.clip")); got != value {
		t.Fatalf("selection %q", got)
	}
	if err := command("get", ""); err != nil || result.String() != value {
		t.Fatalf("get: %q, %v", &result, err)
	}
	for target, want := range map[string]string{"image/png": "", "text/plain;charset=UTF-8": value} {
		if err := os.WriteFile(filepath.Join(dir, "Xauthority.target"), []byte(target), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := command("get", ""); err != nil || result.String() != want {
			t.Fatalf("reading %s: %q, %v", target, &result, err)
		}
	}
	for _, invalid := range []string{"", ":1.0", ":1\n", "remote:71", ":+71"} {
		if err := os.WriteFile(filepath.Join(dir, "display"), []byte(invalid), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := command("set", value); err == nil {
			t.Fatalf("accepted display %q", invalid)
		}
	}
}

func TestClipboardOwner(t *testing.T) {
	b := newInstallBox(t)
	b.fake("xclip", `[ "$DISPLAY" = ":93" ] || exit 2
cat >"$XAUTHORITY.clip"`)
	t.Setenv("PATH", b.bin)
	dir := b.dir
	if err := os.WriteFile(filepath.Join(dir, "display"), []byte(":93"), 0o600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan net.Conn)
	listener, err := listenClipboard(t.Context(), dir, requests)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if fi, err := os.Stat(filepath.Join(dir, "clipboard.sock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket permissions: %v, %v", fi, err)
	}
	// Deliberately give the client a wrong display. Only the supervisor
	// decides where to paste, with no client-provided command or display.
	clip := xClipboard(":42", filepath.Join(dir, "foreign"))
	text := strings.Repeat("🔬", MaxClipboardBytes/4)
	done := make(chan error, 1)
	go func() { done <- clip.set(t.Context(), dir, []byte(text)) }()
	select {
	case conn := <-requests:
		serveClipboardSet(t.Context(), dir, "xfce", conn)
	case err := <-done:
		t.Fatalf("clipboard owner bypassed: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := b.read("Xauthority.clip"); got != text {
		t.Fatalf("clipboard owner stored %d bytes, want %d", len(got), len(text))
	}
	for _, bad := range []ClipboardFrame{{Code: ClipboardGet}, {Code: ClipboardSet, Text: "bad\x00text"}} {
		client, server := net.Pipe()
		go serveClipboardSet(t.Context(), dir, "xfce", server)
		if _, err := client.Write(bad.Encode()); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadClipboardFrame(client); !errors.Is(err, io.EOF) {
			t.Fatalf("accepted invalid owner request: %v", err)
		}
		_ = client.Close()
	}
}

func TestClipboardDisplay(t *testing.T) {
	b := newInstallBox(t)
	b.fake("xclip", "exit 1")
	t.Setenv("PATH", b.bin)
	dir := filepath.Join(b.dir, "session")
	public := filepath.Join(b.dir, ".X11-unix")
	run := filepath.Join(dir, "run")
	for _, path := range []string{run, public} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The outer Xvnc, a foreign GNOME session, and the inner public
	// and private Xwayland displays of our own session.
	for _, name := range []string{"X24", "X1024", "X1030", "X1031"} {
		socket, err := net.Listen("unix", filepath.Join(public, name))
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		if name != "X1024" && !rememberSocket(dir, b.dir, name) {
			t.Fatal("could not record display")
		}
	}
	clip, err := sessionClipboard(dir, b.dir, "gnome")
	if err != nil || !clip.x11 || !slices.Contains(clip.env, "DISPLAY=:24") {
		t.Fatalf("old X11 selection: %+v, %v", clip, err)
	}
	auth := filepath.Join(run, ".mutter-Xwaylandauth.secret")
	if err := os.WriteFile(auth, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	clip, err = sessionClipboard(dir, b.dir, "gnome")
	if err != nil || !clip.x11 || !slices.Contains(clip.env, "DISPLAY=:1030") || !slices.Contains(clip.env, "XAUTHORITY="+auth) {
		t.Fatalf("inner GNOME selection: %+v, %v", clip, err)
	}
	for _, name := range []string{"X1030", "X1031"} {
		if err := os.Remove(filepath.Join(public, name)); err != nil {
			t.Fatal(err)
		}
	}
	// An older devkit session with neither inner xclip nor wl-clipboard
	// can still use the outer clipboard through the existing RFB channel.
	if _, err := sessionClipboard(dir, b.dir, "gnome"); !errors.Is(err, errClipboardUnsupported) {
		t.Fatalf("legacy devkit fallback: %v", err)
	}
	b.fake("wl-copy", "exit 1")
	b.fake("wl-paste", "exit 1")
	clip, err = sessionClipboard(dir, b.dir, "gnome")
	if err != nil || clip.x11 || !slices.Contains(clip.env, "WAYLAND_DISPLAY=wayland-0") {
		t.Fatalf("missing inner sockets: %+v, %v", clip, err)
	}
}

func TestXtermClipboardShortcuts(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	for _, custom := range []string{"", "/custom/Xdefaults"} {
		t.Setenv("XENVIRONMENT", custom)
		t.Setenv("LANG", "")
		if custom != "" {
			t.Setenv("LANG", "fr_FR.UTF-8")
		}
		dir := t.TempDir()
		t.Cleanup(func() { removeSessionDir(dir) })
		env, err := profile(dir, "gnome")
		if err != nil {
			t.Fatal(err)
		}
		var resources string
		for _, entry := range env {
			if path, ok := strings.CutPrefix(entry, "XENVIRONMENT="); ok {
				resources = path
			}
		}
		if custom != "" {
			if resources != custom || slices.Contains(env, "LC_CTYPE=C.UTF-8") {
				t.Fatal("overwrote explicit user X resources or locale")
			}
			continue
		}
		if !slices.Contains(env, "LC_CTYPE=C.UTF-8") {
			t.Fatal("no UTF-8 character set on a minimal image")
		}
		if resources != filepath.Join(dir, "config", "Xdefaults") {
			t.Fatalf("non-private X resources %q", resources)
		}
		data, err := os.ReadFile(resources)
		if err != nil {
			t.Fatal(err)
		}
		bindings := string(data)
		if !strings.Contains(bindings, "XTerm*VT100.Translations: #override") ||
			strings.Count(bindings, "<Key>") != 2 ||
			!strings.Contains(bindings, "Ctrl Shift <Key>v: insert-selection(CLIPBOARD)") ||
			!strings.Contains(bindings, "Ctrl Shift <Key>c: copy-selection(CLIPBOARD)") {
			t.Fatalf("unexpected xterm shortcuts %q", bindings)
		}
	}
}
