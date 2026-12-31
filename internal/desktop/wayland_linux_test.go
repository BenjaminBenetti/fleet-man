package desktop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// Exercise the embedded launcher without a real display, system bus, desktop
// or session user. The compositor writes its arguments and stays alive until
// the readiness marker appears. Use a bound even if readiness regresses.
func TestWaylandLauncher(t *testing.T) {
	for _, test := range []struct {
		name, desktop, want string
	}{
		{"nested", "gnome", "gnome-shell --wayland --nested --sm-disable 1440x900"},
		{"devkit", "gnome", "gnome-shell --wayland --headless"},
		{"plasma", "kde", "--xwayland --exit-with-session plasmashell"},
		{"hyprland", "hyprland", "--exit-with-session "},
		{"failed", "kde", "org.kde.plasmashell exited during startup"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newInstallBox(t)
			for _, tool := range []string{"awk", "cat", "cp", "grep"} {
				b.tool(tool)
			}
			b.fake("gsettings", "exit 0")
			b.fake("gdbus", `if [ "$TEST" = failed ]; then sleep 0.1; exit 1; fi`)
			b.fake("xprop", "exit 0")
			b.fake("xdotool", `case "$1" in
    getdisplaygeometry) echo "1440 900";;
    windowsize) echo "$*" >>"$HOME/windows";;
esac`)
			// A small vncconfig window should never receive the keyboard.
			// The compositing window exists before it can accept focus.
			b.fake("xwininfo", `case "$1" in
    -root)
        echo '0xa1 "VNC config": ("Vncconfig" "Vncconfig") 300x100+0+0  +0+0'
        echo '0xb2 "A localized title": () 1440x900+0+0  +0+0';;
    -id)
        if [ ! -f "$HOME/seen" ]; then
            echo 'Map State: IsUnMapped'
            : >"$HOME/seen"
        else
            echo 'Map State: IsViewable'
        fi;;
esac`)
			b.fake("xev", "echo 'ConfigureNotify event, serial 18'")
			const record = `echo "${0##*/} $* ${MUTTER_DEBUG_DUMMY_MODE_SPECS:-} ${GDK_BACKEND:-}" >>"$HOME/launch"
for n in 1 2 3 4 5 6 7 8 9 10; do
    [ -e "$XDG_RUNTIME_DIR/fleet-desktop-ready" ] && exit 0
    sleep 0.1
done
exit 1`
			b.fake("kwin_wayland", `if [ "$1" = --help ]; then exit 126; fi
if [ "$TEST" = failed ]; then exit 1; fi
`+record)
			b.fake("gnome-shell", `if [ "$1" = --help ]; then
    [ "$TEST" != nested ] || echo --nested
    exit 0
fi
[ "$RUNNING_UNDER_GDM" = 1 ] || exit 1
`+record)
			b.fake("pipewire", "exit 0")
			b.fake("wireplumber", "exit 0")
			b.fake("mutter-devkit", record)
			b.fake("hyprctl", `case "$3" in
    monitors) echo 'Monitor WAYLAND-1 (ID 0):';;
    dispatch) echo "$4" >"$HOME/quit";;
esac`)
			b.fake("Hyprland", "echo 'Hyprland 0.57.2'")
			b.fake("start-hyprland", "exit 0")

			if test.name == "devkit" {
				socket, err := net.Listen("unix", filepath.Join(b.dir, "pipewire-0"))
				if err != nil {
					t.Fatal(err)
				}
				defer socket.Close()
			}

			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			argv := waylandCommand(test.desktop)
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Env = []string{"PATH=" + b.bin, "HOME=" + b.dir, "TEST=" + test.name,
				"DISPLAY=:89", "XDG_RUNTIME_DIR=" + b.dir, "XDG_CONFIG_HOME=" + b.dir, "DBUS_SESSION_BUS_ADDRESS=private"}
			if test.name == "hyprland" {
				cmd.Stdin = strings.NewReader("stop\n")
			}
			out, err := cmd.CombinedOutput()
			if test.name == "failed" {
				if err == nil || !bytes.Contains(out, []byte(test.want)) {
					t.Fatalf("expected an early compositor failure, got %v: %s", err, out)
				}
				if _, err := os.Stat(filepath.Join(b.dir, "fleet-desktop-ready")); !os.IsNotExist(err) {
					t.Fatal("failed compositor reported readiness")
				}
				return
			}
			if err != nil {
				t.Fatalf("%s launch: %v: %s", test.name, err, out)
			}
			if _, err := os.Stat(filepath.Join(b.dir, "fleet-desktop-ready")); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(filepath.Join(b.dir, "fleet-wayland-clipboard"))
			if (err == nil) != (test.name != "devkit") {
				t.Fatalf("wrong clipboard mode for %s: %v", test.name, err)
			}
			got := b.read("launch")
			if !strings.Contains(got, test.want) {
				t.Errorf("launch = %q, want %q", got, test.want)
			}
			if test.name == "devkit" && !strings.Contains(got, "mutter-devkit   x11") {
				t.Errorf("Mutter devkit must use the outer X display: %q", got)
			}
			if test.name == "hyprland" {
				if !strings.Contains(got, "start-hyprland") || !strings.Contains(b.read("hypr/hyprland.lua"), "foot") {
					t.Errorf("Hyprland missing launcher or terminal: %q", got)
				}
				if got := b.read("quit"); got != "hl.dsp.exit()\n" {
					t.Errorf("Hyprland shutdown: %q", got)
				}
			}
			windows := b.read("windows")
			if !strings.Contains(windows, "windowfocus 0xb2") || strings.Contains(windows, "0xa1") {
				t.Errorf("focused wrong preview: %q", windows)
			}
			if resized := strings.Count(windows, "windowsize") > 1; resized != (test.name != "nested") {
				t.Errorf("unexpected resize behavior: %q", windows)
			}
		})
	}
}

func TestWaylandClipboard(t *testing.T) {
	b := newInstallBox(t)
	b.fake("wl-copy", `[ "$*" = "--type text/plain;charset=utf-8" ] || exit 1
[ -z "$WAYLAND_SOCKET$DISPLAY$DBUS_SESSION_BUS_ADDRESS" ] || exit 2
[ ! -f "$XDG_RUNTIME_DIR/blocked" ] || exit 3
cat >"$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY.txt"`)
	b.fake("wl-paste", `[ "$*" = "--no-newline --type text" ] || exit 1
cat "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY.txt"`)
	t.Setenv("PATH", b.bin)
	t.Setenv("WAYLAND_SOCKET", "999")
	t.Setenv("DISPLAY", ":42")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "foreign")
	base := filepath.Join(b.dir, "sessions")
	for _, test := range []struct{ desktop, display string }{
		{"gnome", "wayland-0"}, {"kde", "wayland-0"}, {"hyprland", "wayland-1"},
	} {
		s := Session{ID: testDesktopID(), Environment: test.desktop}
		lease, err := reserve(base, &s)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Close()
		run := filepath.Join(lease.Name(), "run")
		if err := os.Mkdir(run, 0o700); err != nil {
			t.Fatal(err)
		}
		request := func(action, text string, out io.Writer) error {
			// Coder never sends EOF. Split the bytes and fail immediately if
			// the helper tries another read after the declared payload.
			in := iotest.OneByteReader(io.MultiReader(strings.NewReader(text), iotest.ErrReader(errors.New("read past clipboard text"))))
			return runHelper(t.Context(), base, ClipboardArgs(s.ID, action, len(text))[2:], in, out)
		}
		if err := request("get", "", io.Discard); !errors.Is(err, errMissing) {
			t.Fatalf("accepted clipboard before startup: %v", err)
		}
		if err := os.WriteFile(filepath.Join(lease.Name(), "ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := request("get", "", io.Discard); helperStatus(err) != ExitClipboardFallback {
			t.Fatalf("expected viewer clipboard fallback: %v", err)
		}
		if err := os.WriteFile(filepath.Join(run, "fleet-wayland-clipboard"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		text := "hello 世界\n" + test.desktop + "\n"
		if err := request("set", text, io.Discard); err != nil {
			t.Fatal(err)
		}
		// Mixed versions must never interpret unframed data as a set.
		for _, args := range [][]string{
			{"clipboard", s.ID, "set"},
			{"clipboard", s.ID, "set", "-1"},
			{"clipboard", s.ID, "set", "abc"},
			{"clipboard", s.ID, "set", strconv.Itoa(MaxClipboardBytes + 1)},
		} {
			if err := runHelper(t.Context(), base, args, strings.NewReader("bad"), io.Discard); err == nil {
				t.Fatalf("accepted invalid clipboard arguments %q", args)
			}
		}
		if err := runHelper(t.Context(), base, ClipboardArgs(s.ID, "set", 4)[2:], strings.NewReader("bad"), io.Discard); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("short clipboard payload: %v", err)
		}
		clipboard := filepath.Join(run, test.display+".txt")
		if got, err := os.ReadFile(clipboard); err != nil || string(got) != text {
			t.Fatalf("wrong clipboard: %q, %v", got, err)
		}
		var got bytes.Buffer
		if err := request("get", "", &got); err != nil || got.String() != text {
			t.Fatalf("got %q, %v", &got, err)
		}
		if err := os.WriteFile(filepath.Join(run, "blocked"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := request("set", text, io.Discard); err == nil {
			t.Fatal("reported success when wl-copy failed")
		}
		if err := os.Remove(filepath.Join(run, "blocked")); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []string{"invalid\x80", "nul\x00", strings.Repeat("X", MaxClipboardBytes+1)} {
			if err := request("set", invalid, io.Discard); err == nil {
				t.Fatal("set accepted invalid text")
			}
			if err := os.WriteFile(clipboard, []byte(invalid), 0o600); err != nil {
				t.Fatal(err)
			}
			got.Reset()
			if err := request("get", "", &got); err == nil || got.Len() != 0 {
				t.Fatal("get returned invalid text")
			}
		}
	}
}
