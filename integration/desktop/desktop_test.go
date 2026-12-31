// Package desktop_test runs the in-instance part of desktop sessions against
// real distribution packages. See integration/README.md for the opt-in switch.
package desktop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

func TestDesktop(t *testing.T) {
	image := os.Getenv("FLEET_DESKTOP_TEST_IMAGE")
	if image == "" {
		t.Skip("set FLEET_DESKTOP_TEST_IMAGE to run the Docker desktop tests")
	}
	envs := []string{"xfce", "kde"}
	if override := os.Getenv("FLEET_DESKTOP_TEST_ENVS"); override != "" {
		envs = strings.Split(override, ",")
	}
	for _, env := range envs {
		if !desktop.ValidEnvironment(env) {
			t.Fatalf("unknown desktop environment %q", env)
		}
	}

	c := newInstance(t, image)
	c.checkSessions()
	c.ensure(envs[0])

	// Two simultaneous launches by the same user must have distinct automatic
	// names, displays, session buses and viewer connections.
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	one := c.launch(a, envs[0], "")
	two := c.launch(b, envs[0], "")
	first, second := one(), two()
	if first.Name == second.Name {
		t.Fatalf("both desktops were named %q", first.Name)
	}
	c.checkSessions(first, second)
	c.run([]string{"sh", "-ec", `
		for id; do
			dir=/tmp/fleet-desktops-$(id -u)/$id
			test -S "$dir/rfb.sock"
			test "$(stat -c %a "$dir")" = 700
			test "$(stat -c %a "$dir/rfb.sock")" = 600
			test "$(stat -c %a "$dir/Xauthority")" = 600
		done
		# The only two displays in this fresh container should not have
		# VNC or X11 TCP listeners, even on loopback.
		for tcp in /proc/net/tcp /proc/net/tcp6; do
			[ -r "$tcp" ] || continue
			while read -r index address peer state rest; do
				[ "$state" = 0A ] || continue
				case "$((0x${address##*:}))" in
					59??|60??) echo "unexpected display listener: $address" >&2; exit 1;;
				esac
			done < "$tcp"
		done
	`, "sh", a, b})

	before := c.view(second)

	// Install and start other desktops without stopping the first two.
	sessions := []desktop.Session{first, second}
	for i, env := range envs[1:] {
		c.ensure(env)
		id := fmt.Sprintf("%032x", i+1)
		s := c.launch(id, env, fmt.Sprintf("test %d %s", i+1, env))()
		sessions = append(sessions, s)
	}
	c.checkSessions(sessions...)
	c.checkDisplays()
	c.prepareGuestTools()

	// A panel can grow, shrink and revisit an odd size on one connection.
	// A viewer reconnect must retain that size, and other sessions must
	// keep their own displays and clipboard contents throughout.
	changed := size{1001, 713}
	if before == changed {
		changed = size{1203, 801}
	}
	var copied []desktop.Session
	for _, s := range sessions {
		if s.ID != b {
			t.Run(s.Name+"/resize", func(t *testing.T) {
				guest := instance{t, c.id}
				guest.view(s, changed, size{533, 301}, size{1759, 1021}, size{1280, 800}, changed)
				guest.checkSize(s, changed)
			})
			if os.Getenv("FLEET_DESKTOP_TEST_INPUT") == "1" {
				t.Run(s.Name+"/input", func(t *testing.T) {
					instance{t, c.id}.checkInput(s)
				})
			}
		}
		t.Run(s.Name+"/clipboard", func(t *testing.T) {
			instance{t, c.id}.checkClipboard(s)
			copied = append(copied, s)
		})
	}
	t.Run("resize-isolation", func(t *testing.T) {
		instance{t, c.id}.checkSize(second, before)
	})
	if len(copied) > 1 {
		t.Run("clipboard-isolation", func(t *testing.T) {
			guest := instance{t, c.id}
			for _, s := range copied {
				guest.checkGuestClipboard(s, guestText(s))
			}
		})
	}

	// Registry mutations, exit statuses and cleanup via the same helper the
	// daemon and GUI use. The remaining desktops must still serve pixels.
	previous := c.view(first)
	c.wantExit(desktop.ExitDuplicate, desktop.RenameArgs(a, second.Name))
	sessions[0].Name = "renamed desktop"
	c.run(desktop.RenameArgs(a, sessions[0].Name))
	c.checkSessions(sessions...)
	c.checkSize(first, previous)
	for i, s := range sessions {
		c.run(desktop.StopArgs(s.ID))
		c.wantExit(desktop.ExitNotFound, desktop.AttachArgs(s.ID))
		c.checkSessions(sessions[i+1:]...)
		if i+1 < len(sessions) {
			c.view(sessions[i+1])
		}
	}
	c.run([]string{"sh", "-ec", `
		for socket in /tmp/.X11-unix/X* /tmp/fleet-desktops-*/*/rfb.sock; do
			if [ -S "$socket" ]; then echo "leaked socket: $socket" >&2; exit 1; fi
		done
	`})
}

type instance struct {
	t  *testing.T
	id string
}

func fleetBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("FLEET_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "fleet")
		// A Linux devcontainer daemon can stage its own full build.
		build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/fleet")
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
		run(t, build)
	}
	return bin
}

func newInstance(t *testing.T, image string) instance {
	t.Helper()
	bin := fleetBinary(t)
	// No bind mounts, host display, privileged mode or systemd. Only expose a
	// GPU render node when explicitly requested for a compositor that needs it.
	args := []string{"run", "--init", "-d", "--rm", "--ulimit", "core=0:0", "--entrypoint", "sleep"}
	node := os.Getenv("FLEET_DESKTOP_TEST_RENDER_NODE")
	if node != "" {
		st, err := os.Lstat(node)
		if !regexp.MustCompile(`^/dev/dri/renderD[0-9]+$`).MatchString(node) || err != nil || st.Mode()&os.ModeCharDevice == 0 {
			t.Fatalf("expected a local GPU render node, got %q", node)
		}
		args = append(args, "--device", node+":"+node+":rw")
		// Linux commonly makes render nodes writable only to group render.
		// Give the disposable user that numeric group, never group root.
		if st.Mode()&0006 != 0006 {
			group := strings.TrimSpace(run(t, exec.CommandContext(t.Context(), "stat", "-c", "%g", node)))
			if group == "0" || st.Mode()&0060 != 0060 {
				t.Fatalf("%s has no non-root group with read and write access", node)
			}
			args = append(args, "--group-add", group)
		}
	}
	id := strings.TrimSpace(run(t, exec.CommandContext(t.Context(), "docker", append(args, "--", image, "infinity")...)))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "docker", "stop", "-t", "1", id).CombinedOutput(); err != nil {
			t.Errorf("stop test container %s: %v: %s", id, err, out)
		}
	})
	run(t, exec.CommandContext(t.Context(), "docker", "cp", bin, id+":/usr/bin/fleet"))
	c := instance{t, id}
	run(t, c.command(t.Context(), "root", []string{"sh", "-ec", `
		if id -u desk >/dev/null 2>&1; then
			test "$(id -u desk)" != 0
		elif command -v useradd >/dev/null; then
			useradd -m -s /bin/sh desk
		else
			adduser -D -s /bin/sh desk
		fi
	`}))
	if node != "" {
		c.run([]string{"sh", "-ec", `test -c "$1" && test -r "$1" && test -w "$1" || { echo "desk cannot access $1" >&2; exit 1; }`, "sh", node})
	}
	return c
}

func (c instance) command(ctx context.Context, user string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", "-u", user, c.id}, args...)...)
}

// Keep a non-TTY docker exec open across several requests, like the GUI.
func (c instance) stream(args []string, budget time.Duration) (io.Reader, io.Writer, func()) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), budget)
	cmd := c.command(ctx, "desk", args)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		c.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		c.t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		c.t.Fatal(err)
	}
	return out, in, func() {
		defer cancel()
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			c.t.Errorf("close %s stream: %v: %s", args[0], err, &stderr)
		}
	}
}

func run(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			out = append(out, exit.Stderr...)
		}
		t.Fatalf("%s: %v\n%s", cmd.Args[0], err, out[max(0, len(out)-4096):])
	}
	return string(out)
}

func (c instance) run(args []string) string {
	c.t.Helper()
	return run(c.t, c.command(c.t.Context(), "desk", args))
}

func (c instance) wantExit(status int, args []string) {
	c.t.Helper()
	out, err := c.command(c.t.Context(), "desk", args).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != status {
		c.t.Fatalf("%v: expected exit %d, got %v: %s", args, status, err, out)
	}
}

func (c instance) probe() desktop.Probe {
	c.t.Helper()
	output := c.run([]string{"sh", "-c", desktop.ProbeScript()})
	p, err := desktop.ParseProbe(output, true)
	if err != nil {
		c.t.Fatalf("probe: %v\n%s", err, output)
	}
	return p
}

func (c instance) ensure(env string) {
	c.t.Helper()
	p := c.probe()
	installed := func(p desktop.Probe) bool {
		for _, e := range p.Environments {
			if e.ID == env {
				if e.UnavailableReason != "" {
					c.t.Fatalf("%s on %s: %s", env, p.Distribution, e.UnavailableReason)
				}
				return e.Installed
			}
		}
		c.t.Fatalf("missing desktop %s on %s", env, p.Distribution)
		return false
	}
	if installed(p) {
		c.t.Logf("%s already installed on %s", env, p.Distribution)
		return
	}
	c.t.Logf("installing %s on %s", env, p.Distribution)
	script, err := desktop.InstallScript(env, p)
	if err != nil {
		c.t.Fatal(err)
	}
	user := "desk"
	if p.UseRoot {
		user = "root"
	}
	run(c.t, c.command(c.t.Context(), user, []string{"sh", "-c", script}))
	if !installed(c.probe()) {
		c.t.Fatalf("install succeeded but %s is still missing", env)
	}
}

func (c instance) launch(id, env, name string) func() desktop.Session {
	c.t.Helper()
	cmd := c.command(c.t.Context(), "desk", desktop.CreateArgs(id, env, name))
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	// Reap the other concurrent launch if one fails the test first.
	wait := sync.OnceValue(cmd.Wait)
	c.t.Cleanup(func() { _ = wait() })
	return func() desktop.Session {
		c.t.Helper()
		if err := wait(); err != nil {
			c.t.Fatalf("launch %s: %v\n%s\n%s", env, err, &stderr, &out)
		}
		var s desktop.Session
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			c.t.Fatalf("launch %s: %v: %s", env, err, &out)
		}
		if s.ID != id || s.Environment != env || s.Name == "" || name != "" && s.Name != name {
			c.t.Fatalf("unexpected session %+v", s)
		}
		c.t.Logf("started %s as %q (%s)", env, s.Name, s.ID)
		return s
	}
}

func (c instance) checkSessions(want ...desktop.Session) {
	c.t.Helper()
	out := c.run(desktop.ListArgs())
	var sessions []desktop.Session
	if err := json.Unmarshal([]byte(out), &sessions); err != nil {
		c.t.Fatalf("list: %v: %s", err, out)
	}
	if len(sessions) != len(want) {
		c.t.Fatalf("sessions: got %+v, want %+v", sessions, want)
	}
	for _, s := range want {
		if !slices.Contains(sessions, s) {
			c.t.Fatalf("session %+v missing from %+v", s, sessions)
		}
	}
}

// Xwayland can reserve a filesystem socket without an abstract socket.
// A later Xvnc must not replace that socket, even if both RFB streams work.
func (c instance) checkDisplays() {
	c.t.Helper()
	seen := make(map[string]bool)
	for line := range strings.Lines(c.run([]string{"cat", "/proc/net/unix"})) {
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[3] != "00010000" || !strings.HasPrefix(fields[7], "/tmp/.X11-unix/X") {
			continue
		}
		path := fields[7]
		if seen[path] {
			c.t.Fatalf("multiple X servers listening at %s", path)
		}
		seen[path] = true
	}
}
