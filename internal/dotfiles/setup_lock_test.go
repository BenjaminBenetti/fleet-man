package dotfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// dotfilesSandbox is a sandbox with the real flock and sleep, a git that
// "clones" the install script, and a SetupScript for it.
func dotfilesSandbox(t *testing.T, install string) (b *sandbox, setup string) {
	t.Helper()
	b = newSandbox(t, map[string]string{"git": `mkdir -p "$3/.git" && cat "$BOX/install.sh" >"$3/install.sh"`})
	for _, tool := range []string{"date", "flock", "setsid", "sleep"} {
		b.tool(tool)
	}
	if err := os.WriteFile(b.path("install.sh"), []byte(install), 0o644); err != nil {
		t.Fatal(err)
	}
	config := state.DefaultConfig()
	config.DotfilesSettings.RepoURL = "repo"
	config.DotfilesSettings.InstallScript = "install.sh"
	return b, SetupScript(config)
}

// waitFor waits for a file that the sandbox's scripts make.
func (b *sandbox) waitFor(name string) {
	b.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(b.path(name)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("no %s", name)
		}
	}
}

func (b *sandbox) touch(name string) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(b.path(name)), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(b.path(name), nil, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

// startAndKill runs script until its install script has started, then kills the
// shell it was given to, as the end of an exec does. The install goes on, until
// the test says go, at its end if not before.
func (b *sandbox) startAndKill(script string) {
	b.t.Helper()
	cmd := b.command("/bin/sh", script+":")
	if err := cmd.Start(); err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { b.touch("go") })
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	b.waitFor("started")
}

// touchAfter makes name after d, unless the test is over by then. The end of
// the test waits until that is settled, so the file is never made after it.
func (b *sandbox) touchAfter(d time.Duration, name string) {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
			if err := os.WriteFile(b.path(name), nil, 0o644); err != nil {
				b.t.Error(err)
			}
		case <-stop:
		}
	}()
	b.t.Cleanup(func() {
		close(stop)
		<-done
	})
}

// untilGo waits until the test says go. It gives up, failing, when the
// sandbox is gone or after a minute: whatever becomes of the test, nothing it
// started waits on for ever.
const untilGo = `n=0; until [ -e "$BOX/go" ]; do [ -d "$BOX" ] && [ "$n" -lt 1200 ] || exit 1; n=$((n+1)); sleep 0.05; done; `

// installUntilGo is an install script that runs until the test says so.
const installUntilGo = `echo run >>"$BOX/calls"; : >"$BOX/started"; ` + untilGo + `echo end >>"$BOX/calls"; `

func TestSetupScriptRunsInstallInClone(t *testing.T) {
	b, setup := dotfilesSandbox(t, `pwd; echo "args $#"; ( : >&9 ) 2>/dev/null && echo "has the lock"; exit 3`)
	cmd := b.command("/bin/sh", setup)
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 3 || !strings.HasSuffix(string(out), "/home/dotfiles\nargs 0\n") {
		t.Errorf("exit %d, want the install script's 3, out:\n%s", code, out)
	}
	if _, err := os.Stat(b.path("home", "dotfiles", installedMarker)); !os.IsNotExist(err) {
		t.Errorf("a failed install left its marker: %v", err)
	}
}

// The exec that started the dotfiles' install is gone, the install is not.
func TestTmuxWaitsForInstallThatOutlivedItsExec(t *testing.T) {
	b, setup := dotfilesSandbox(t, installUntilGo)
	b.fake("apt-get", "")
	b.startAndKill(setup)

	launch := b.command("/bin/sh", setup+TmuxEnsureInstalled+"echo launched")
	done := make(chan string)
	go func() {
		out, _ := launch.CombinedOutput()
		done <- string(out)
	}()
	select {
	case out := <-done:
		t.Fatalf("did not wait:\n%s", out)
	case <-time.After(1500 * time.Millisecond):
	}
	if calls := b.calls(); strings.Contains(calls, "apt-get") {
		t.Errorf("apt-get ran beside the install script:\n%s", calls)
	}
	b.touch("go")
	out := <-done
	if !strings.Contains(out, "Waiting for another install") || !strings.HasSuffix(out, "launched\n") {
		t.Errorf("out:\n%s", out)
	}
	if calls := b.calls(); strings.Count(calls, "run\n") != 1 || aptSteps(calls) != "fetch install" ||
		strings.Index(calls, "end\n") > strings.Index(calls, "apt-get") {
		t.Errorf("calls:\n%s", calls)
	}
}

// And the other way round: the install script's apt-get would not wait.
func TestDotfilesWaitForTmuxInstall(t *testing.T) {
	b, setup := dotfilesSandbox(t, `echo run >>"$BOX/calls"`)
	b.fake("apt-get", `case "$*" in *download*) ;; *) : >"$BOX/started"; `+untilGo+`echo end >>"$BOX/calls";; esac`)
	b.startAndKill(TmuxEnsureInstalled)
	dots := b.command("/bin/sh", setup)
	if err := dots.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	b.touch("go")
	if err := dots.Wait(); err != nil {
		t.Fatal(err)
	}
	if calls := b.calls(); !strings.Contains(calls, "end\n") || strings.Index(calls, "end\n") > strings.Index(calls, "run\n") {
		t.Errorf("calls:\n%s", calls)
	}
}

func TestConcurrentLaunchesInstallTmuxOnce(t *testing.T) {
	b, _ := dotfilesSandbox(t, "")
	b.tool("cat")
	b.fake("apt-get", `( : >&9 ) 2>/dev/null && echo LEAK >>"$BOX/calls"; case "$*" in *download*) ;; *) sleep 0.2; printf '#!/bin/sh\n' >"$BOX/bin/tmux.new"; chmod 755 "$BOX/bin/tmux.new"; mv "$BOX/bin/tmux.new" "$BOX/bin/tmux";; esac`)
	b.tool("mv")
	done := make(chan string)
	for range 4 {
		// What follows the snippet, a tmux server, must not have the lock.
		cmd := b.command("/bin/sh", TmuxEnsureInstalled+`( : >&9 ) 2>/dev/null && echo LEAK; tmux && echo launched`)
		go func() {
			out, _ := cmd.CombinedOutput()
			done <- string(out)
		}()
	}
	for range 4 {
		if out := <-done; !strings.HasSuffix(out, "launched\n") || strings.Contains(out, "LEAK") {
			t.Errorf("out:\n%s", out)
		}
	}
	if calls := b.calls(); aptSteps(calls) != "fetch install" || strings.Contains(calls, "LEAK") {
		t.Errorf("calls:\n%s", calls)
	}
}

// A daemon the install script leaves behind (sshfs, say) has no part in the
// lock.
func TestInstallScriptsDaemonDoesNotKeepTheLock(t *testing.T) {
	b, setup := dotfilesSandbox(t, `( : >"$BOX/started"; `+untilGo+`) >/dev/null 2>&1 &`)
	t.Cleanup(func() { b.touch("go") })
	if out, err := b.command("/bin/sh", setup).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b.waitFor("started")
	if out, err := b.command("/bin/sh", `flock -n "$HOME/.fleet/setup.lock" sh -c :`).CombinedOutput(); err != nil {
		t.Errorf("the lock is still held: %v\n%s", err, out)
	}
}

// An install script that hangs, on a prompt say, must not keep tmux out.
func TestTmuxGoesOnPastHangingInstall(t *testing.T) {
	b, setup := dotfilesSandbox(t, strings.ReplaceAll(installUntilGo, "sleep", "realsleep"))
	real, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("needs sleep")
	}
	if err := os.Symlink(real, b.path("bin", "realsleep")); err != nil {
		t.Fatal(err)
	}
	b.startAndKill(setup)
	for _, tool := range []string{"date", "sleep"} {
		if err := os.Remove(b.path("bin", tool)); err != nil {
			t.Fatal(err)
		}
	}
	b.fake("date", `cat "$BOX/clock"`)
	b.fake("sleep", passTime)
	b.fake("apt-get", "")
	if _, calls := b.install(); strings.Count(calls, "sleep 1\n") != setupLockWait || aptSteps(calls) != "fetch install" {
		t.Errorf("waited %ds, want %d; steps %q", strings.Count(calls, "sleep 1\n"), setupLockWait, aptSteps(calls))
	}
}

func TestRetryScript(t *testing.T) {
	for _, tt := range []struct {
		name, install string
		finish        bool // the first attempt ends while the retry waits
		code, runs    int
	}{
		{"takes over the success of the attempt still running", installUntilGo, true, 0, 1},
		{"leaves the attempt still running alone", installUntilGo, false, stillRunning, 1},
		{"runs again after a failure", installUntilGo + `[ -e "$BOX/failed" ] || { : >"$BOX/failed"; exit 1; }`, true, 0, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, setup := dotfilesSandbox(t, tt.install)
			b.startAndKill(setup)
			wait := time.Second
			if !tt.finish {
				// Late enough for the retry to be done, unless it waits on.
				b.touchAfter(10*time.Second, "go")
			} else {
				wait = 20 * time.Second
				b.touchAfter(200*time.Millisecond, "go")
			}
			retry := b.command("/bin/sh", RetryScript(setup, wait))
			out, _ := retry.CombinedOutput()
			if code := retry.ProcessState.ExitCode(); code != tt.code {
				t.Errorf("exit %d, want %d:\n%s", code, tt.code, out)
			}
			if runs := strings.Count(b.calls(), "run\n"); runs != tt.runs {
				t.Errorf("%d runs, want %d", runs, tt.runs)
			}
			if _, err := os.Stat(b.path("home", "dotfiles", "install.sh")); err != nil {
				t.Errorf("the clone is gone: %v", err)
			}
		})
	}
}

// Without flock, or a home to keep the lock in, all goes on as if alone.
func TestInstallsWithoutLock(t *testing.T) {
	b, setup := dotfilesSandbox(t, `echo run >>"$BOX/calls"; exit 1`)
	b.fake("apt-get", "")
	if err := os.Remove(b.path("bin", "flock")); err != nil {
		t.Fatal(err)
	}
	if out, err := b.command("/bin/sh", "("+setup+"); ("+RetryScript(setup, time.Second)+"); "+TmuxEnsureInstalled).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if calls := b.calls(); strings.Count(calls, "run\n") != 2 || aptSteps(calls) != "fetch install" {
		t.Errorf("calls:\n%s", calls)
	}
}
