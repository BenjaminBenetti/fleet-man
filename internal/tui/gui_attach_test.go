package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"github.com/creack/pty"
)

// runGUIAttachPre runs what the GUI's attach does before tmux, with a tmux
// that says it is version, and returns its class, client flags and the tmux
// commands it adds.
func runGUIAttachPre(t *testing.T, version string, images bool) string {
	t.Helper()
	bin := t.TempDir()
	fake := "#!/bin/sh\necho 'tmux " + version + "'\n"
	if version == "" {
		fake = "#!/bin/sh\nexit 127\n"
	}
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	script := guiAttach(images).pre + `printf '%s|%s|' "$__fleet_tc" "$__fleet_tf"; printf '[%s]' "$@"`
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pre script: %v\n%s", err, out)
	}
	return string(out)
}

// A question may be in a background window while another visit and a manual
// terminal are also running on this instance. Use only an isolated tmux server.
func TestGUIQuestionAttachToExistingPane(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	dir, err := os.MkdirTemp("/tmp", "fleet-question-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "socket")
	wrapper := "#!/bin/sh\nexec " + shQuote(tmux) + " -f /dev/null -S " + shQuote(sock) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + dir, "PATH=" + dir + ":/usr/bin:/bin", "TERM=xterm-256color", "SHELL=/bin/sh"}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "tmux"), args...)
		cmd.Env = env
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v, %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	const session = "shared~review-2"
	run("new-session", "-d", "-s", session, "sleep 60")
	t.Cleanup(func() { run("kill-server") })
	run("new-session", "-d", "-s", "shared~build", "sleep 60")
	run("new-session", "-d", "-s", "shared~manual", "sleep 60")
	pane := run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "="+session+":", "sleep 60")
	argv := ShellCommandForGUIPane(nil, session, pane, "true", 80, 24, false)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	pt, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pt.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := run("list-clients", "-F", "#{session_name} #{pane_id}")
		if got == session+" "+pane {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("client attached to %q, want %s %s", got, session, pane)
		}
	}
	argv = ShellCommandForGUIPane(nil, "shared~ended", pane, "false", 0, 0, false)
	stale := exec.Command(argv[0], argv[1:]...)
	stale.Env = env
	var exit *exec.ExitError
	if err := stale.Run(); !errors.As(err, &exit) || exit.ExitCode() != 74 {
		t.Fatalf("stale question: %v", err)
	}
	if names := run("list-sessions", "-F", "#{session_name}"); strings.Contains(names, "ended") {
		t.Fatalf("stale action created a terminal: %s", names)
	}
}

func TestGUIAttachByTmuxVersion(t *testing.T) {
	const on = `[;][set][-w][allow-passthrough][%s][;][set-hook][after-new-window][set -w allow-passthrough %s]`
	const off = `[;][set][-wu][allow-passthrough][;][set-hook][-u][after-new-window]`
	cases := []struct {
		version string
		images  bool
		want    string
	}{
		{"3.5a", true, "all|-T RGB|" + strings.ReplaceAll(on, "%s", "all")},
		{"3.4", true, "all|-T RGB|" + strings.ReplaceAll(on, "%s", "all")},
		{"3.10", true, "all|-T RGB|" + strings.ReplaceAll(on, "%s", "all")},
		{"next-3.6", true, "all|-T RGB|" + strings.ReplaceAll(on, "%s", "all")},
		// A build that names no version is a new one.
		{"master", true, "all|-T RGB|" + strings.ReplaceAll(on, "%s", "all")},
		{"3.3a", true, "on|-T RGB|" + strings.ReplaceAll(on, "%s", "on")},
		{"3.5a", false, "all|-T RGB|" + off},
		{"3.3a", false, "on|-T RGB|" + off},
		// No passthrough before 3.3; -T from 3.2.
		{"3.2a", true, "rgb|-T RGB|[]"},
		{"3.1c", true, "||[]"},
		{"2.9", true, "||[]"},
		{"", true, "||[]"},
	}
	for _, c := range cases {
		got := runGUIAttachPre(t, c.version, c.images)
		if got != c.want {
			t.Errorf("tmux %q, images %v:\n got  %s\n want %s", c.version, c.images, got, c.want)
		}
	}
}

func TestGUISessionCommand(t *testing.T) {
	config := state.DefaultConfig()
	gui := ShellCommandForGUISession(config, "fleet-abc", 80, 24, true)[2]
	if !strings.Contains(gui, `exec tmux -u $__fleet_tf new-session -A -s 'fleet-abc'`) {
		t.Errorf("the GUI's tmux client has no flags of its own:\n%s", gui)
	}
	if !strings.HasSuffix(gui, ` "$@"`) {
		t.Errorf("the GUI's tmux commands are not last:\n%s", gui)
	}
	// The rest is a pane's attach.
	pane := ShellCommandForSession(config, "fleet-abc", 80, 24, true)[2]
	extras := guiAttach(true)
	if strings.Replace(strings.TrimSuffix(strings.Replace(gui, extras.pre, "", 1), extras.tail), extras.clientFlags, "", 1) != pane {
		t.Errorf("the GUI's attach differs from a pane's by more than its extras:\n%s\n%s", gui, pane)
	}
	if strings.Contains(pane, "__fleet_") || strings.Contains(pane, "allow-passthrough") {
		t.Errorf("a TUI pane's attach has the GUI's extras:\n%s", pane)
	}
}

// The GUI's attach runs in tmux 3.3 and later: the window option and the hook
// take, and a client of its sets RGB.
func TestGUIAttachInTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, err := os.MkdirTemp("/tmp", "fga")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// Its own socket: never the server of the tmux this may run in.
	sock := filepath.Join(dir, "s")
	env := append(os.Environ(), "TMUX_TMPDIR="+dir, "TMUX=", "TMUX_PANE=", "TERM=xterm-256color", "FLEET_TEST_SOCK="+sock)
	tmux := func(args ...string) string {
		cmd := exec.Command("tmux", append([]string{"-S", sock}, args...)...)
		cmd.Env = env
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { tmux("kill-server") })
	class := runGUIAttachPre(t, strings.TrimPrefix(tmux("-V"), "tmux "), true)
	if !strings.HasPrefix(class, "all|") && !strings.HasPrefix(class, "on|") {
		t.Skipf("tmux before 3.3: %s", class)
	}
	// The attach's own tmux commands, on a detached session.
	script := tmuxClass + `__fleet_tf=; set --; case "$__fleet_tc" in all|on) ` +
		`set -- \; set -w allow-passthrough "$__fleet_tc" \; set-hook after-new-window "set -w allow-passthrough $__fleet_tc" ;; esac; ` +
		`tmux -S "$FLEET_TEST_SOCK" new-session -d -s gui "$@"`
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := strings.SplitN(class, "|", 2)[0]
	if got := tmux("show", "-wv", "-t", "gui:", "allow-passthrough"); got != want {
		t.Errorf("window: allow-passthrough = %q, want %q", got, want)
	}
	tmux("new-window", "-d", "-t", "gui:")
	if got := tmux("show", "-wv", "-t", "gui:1", "allow-passthrough"); got != want {
		t.Errorf("new tab: allow-passthrough = %q, want %q", got, want)
	}
	tmux("new-session", "-d", "-s", "other")
	if got := tmux("show", "-wv", "-t", "other:", "allow-passthrough"); got != "" {
		t.Errorf("another session: allow-passthrough = %q, want it unset", got)
	}
}
