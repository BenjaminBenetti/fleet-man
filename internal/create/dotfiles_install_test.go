package create

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// fakeExecer is a minimal dotfilesExecer that records the commands it is asked
// to build and returns a backend.Cmd produced by make(attempt). attempt is
// 1-based so tests can vary behaviour per try (e.g. hang then succeed).
type fakeExecer struct {
	scripts []string // the `sh -c <script>` argument captured per call
	cmdFor  func(attempt int) *backend.Cmd
}

func (f *fakeExecer) ExecCommand(_ string, command []string) *backend.Cmd {
	if len(command) == 3 {
		f.scripts = append(f.scripts, command[2])
	}
	return f.cmdFor(len(f.scripts))
}

func sleepCmd() *backend.Cmd { return backend.NewCmd(exec.Command("sh", "-c", "sleep 30"), nil) }
func okCmd() *backend.Cmd    { return backend.NewCmd(exec.Command("sh", "-c", "exit 0"), nil) }
func failCmd() *backend.Cmd  { return backend.NewCmd(exec.Command("sh", "-c", "exit 1"), nil) }

// withShortDotfilesKnobs shrinks the package-level timeout/attempts for the
// duration of a test and restores them afterwards, so the retry loop runs in
// milliseconds without containers.
func withShortDotfilesKnobs(t *testing.T, timeout time.Duration, attempts int) {
	t.Helper()
	origTimeout, origAttempts := dotfilesInstallTimeout, dotfilesInstallAttempts
	dotfilesInstallTimeout, dotfilesInstallAttempts = timeout, attempts
	t.Cleanup(func() {
		dotfilesInstallTimeout, dotfilesInstallAttempts = origTimeout, origAttempts
	})
}

// TestInstallDotfilesRetriesOnHangThenWarns verifies the headline requirement:
// a dotfiles install that hangs is killed after the timeout and retried up to
// the attempt limit, after which a single warning is written and the caller
// returns (so the instance starts anyway).
func TestInstallDotfilesRetriesOnHangThenWarns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withShortDotfilesKnobs(t, 50*time.Millisecond, 3)

	fe := &fakeExecer{cmdFor: func(int) *backend.Cmd { return sleepCmd() }}
	var jobLog bytes.Buffer
	start := time.Now()
	installDotfiles(backend.WithJobLog(context.Background(), &jobLog), fe, "fleetx", "inst1", "/ws", "echo install")
	elapsed := time.Since(start)

	if len(fe.scripts) != 3 {
		t.Fatalf("install attempted %d times, want 3", len(fe.scripts))
	}
	// 3 attempts × 50ms ≈ 150ms of deadlines; well under the 30s sleeps.
	if elapsed > 15*time.Second {
		t.Errorf("installDotfiles took %s; expected it to bail out via timeouts", elapsed)
	}

	warn, err := os.ReadFile(state.WarnPath("fleetx", "inst1"))
	if err != nil {
		t.Fatalf("expected a warning file after all attempts failed: %v", err)
	}
	if !strings.Contains(string(warn), "after 3 attempt") {
		t.Errorf("warning = %q, want it to mention the attempt count", string(warn))
	}
	// The same warning goes to the job's provisioning log.
	if !strings.Contains(jobLog.String(), "warning: dotfiles install failed after 3 attempt") {
		t.Errorf("job log = %q, want the warning", jobLog.String())
	}
}

// TestInstallDotfilesSucceedsFirstTry verifies the common path: one successful
// attempt, no retry, no warning, and no destructive rm-rf prefix.
func TestInstallDotfilesSucceedsFirstTry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withShortDotfilesKnobs(t, 5*time.Second, 3)

	fe := &fakeExecer{cmdFor: func(int) *backend.Cmd { return okCmd() }}
	installDotfiles(context.Background(), fe, "fleetx", "inst1", "/ws", "echo install")

	if len(fe.scripts) != 1 {
		t.Fatalf("install attempted %d times, want 1", len(fe.scripts))
	}
	if strings.Contains(fe.scripts[0], "rm -rf") {
		t.Errorf("first attempt should not clear ~/dotfiles, got script %q", fe.scripts[0])
	}
	if _, err := os.Stat(state.WarnPath("fleetx", "inst1")); !os.IsNotExist(err) {
		t.Errorf("expected no warning file on success, stat err = %v", err)
	}
}

// TestInstallDotfilesRecoversOnRetry verifies that a transient failure is
// retried as dotfiles.RetryScript has it, then a later success stops the loop
// with no warning.
func TestInstallDotfilesRecoversOnRetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withShortDotfilesKnobs(t, 5*time.Second, 3)

	fe := &fakeExecer{cmdFor: func(attempt int) *backend.Cmd {
		if attempt == 1 {
			return failCmd()
		}
		return okCmd()
	}}
	installDotfiles(context.Background(), fe, "fleetx", "inst1", "/ws", "echo install")

	if len(fe.scripts) != 2 {
		t.Fatalf("install attempted %d times, want 2 (fail then succeed)", len(fe.scripts))
	}
	if strings.Contains(fe.scripts[0], "rm -rf ~/dotfiles") {
		t.Errorf("first attempt must not clear ~/dotfiles, got %q", fe.scripts[0])
	}
	if want := dotfiles.RetryScript("echo install", dotfilesInstallTimeout*9/10); fe.scripts[1] != want {
		t.Errorf("retry ran %q, want %q", fe.scripts[1], want)
	}
	if _, err := os.Stat(state.WarnPath("fleetx", "inst1")); !os.IsNotExist(err) {
		t.Errorf("expected no warning file once a retry succeeds, stat err = %v", err)
	}
}

// TestInstallDotfilesKeepsOneInstallPastTheTimeout runs the real scripts: an
// install that outlasts its attempt goes on in the instance, so the retry must
// take over its success, not clear its clone and start a second one.
func TestInstallDotfilesKeepsOneInstallPastTheTimeout(t *testing.T) {
	for _, tool := range []string{"git", "flock", "setsid"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s", tool)
		}
	}
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	withShortDotfilesKnobs(t, 500*time.Millisecond, 3)
	install := "echo run >> ~/runs; sleep 1; [ -e install.sh ] && echo done >> ~/runs\n"
	if err := os.WriteFile(filepath.Join(repo, "install.sh"), []byte(install), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "dots"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	config := state.DefaultConfig()
	config.DotfilesSettings.RepoURL = repo
	config.DotfilesSettings.InstallScript = "install.sh"

	fe := &fakeExecer{}
	fe.cmdFor = func(attempt int) *backend.Cmd {
		return backend.NewCmd(exec.Command("sh", "-c", fe.scripts[attempt-1]), nil)
	}
	installDotfiles(context.Background(), fe, "fleetx", "inst1", "/ws", dotfiles.SetupScript(config))

	if len(fe.scripts) < 2 {
		t.Fatal("the first attempt did not time out")
	}
	if runs, _ := os.ReadFile(filepath.Join(home, "runs")); string(runs) != "run\ndone\n" {
		t.Errorf("the install script's runs:\n%swant one, left alone", runs)
	}
	if _, err := os.Stat(state.WarnPath("fleetx", "inst1")); !os.IsNotExist(err) {
		t.Errorf("expected no warning once the install is done, stat err = %v", err)
	}
}
