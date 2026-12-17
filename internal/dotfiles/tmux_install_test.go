package dotfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const listsLocked = `echo "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 9025 (apt-get)" >&2; exit 100`

// runTmuxInstall runs TmuxEnsureInstalled under sh, with only the given fake
// commands (name to sh body) and the few real tools the snippet needs on PATH.
// It returns the output and the fakes' calls, one per line.
func runTmuxInstall(t *testing.T, fakes map[string]string) (out, calls string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("needs sh")
	}
	dir := t.TempDir()
	for _, tool := range []string{"tail", "rm", "cat"} {
		real, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("needs %s", tool)
		}
		if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "calls.log")
	for name, body := range fakes {
		script := "#!" + sh + "\necho \"" + name + " $*\" >> '" + log + "'\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(sh, "-c", TmuxEnsureInstalled+"echo launched")
	cmd.Env = []string{"PATH=" + dir, "FAKES=" + dir}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("snippet: %v\n%s", err, b)
	}
	logged, _ := os.ReadFile(log)
	return string(b), string(logged)
}

func TestTmuxInstallSkippedWhenPresent(t *testing.T) {
	out, calls := runTmuxInstall(t, map[string]string{"tmux": "", "apt-get": ""})
	if out != "launched\n" || calls != "" {
		t.Fatalf("out %q, calls %q", out, calls)
	}
}

func TestTmuxInstallAptCallsWaitForDpkgLock(t *testing.T) {
	_, calls := runTmuxInstall(t, map[string]string{
		"apt-get": "exit 100",
		"sudo":    `exec "$@"`,
	})
	const want = `apt-get -o DPkg::Lock::Timeout=300 update -qq
apt-get -o DPkg::Lock::Timeout=300 install -y -qq tmux
sudo apt-get -o DPkg::Lock::Timeout=300 update -qq
apt-get -o DPkg::Lock::Timeout=300 update -qq
sudo apt-get -o DPkg::Lock::Timeout=300 install -y -qq tmux
apt-get -o DPkg::Lock::Timeout=300 install -y -qq tmux
sudo apk add tmux
sudo dnf install -y tmux
`
	if calls != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", calls, want)
	}
}

// DPkg::Lock::Timeout does not cover the package lists' lock: update has to be
// run again until whoever holds it is done.
func TestTmuxInstallRetriesUpdateWhileListsLocked(t *testing.T) {
	out, calls := runTmuxInstall(t, map[string]string{
		"apt-get": `case "$*" in *update*) [ -e "$FAKES/free" ] || { ` + listsLocked + `; };; esac`,
		"sleep":   `[ -e "$FAKES/once" ] && : > "$FAKES/free"; : > "$FAKES/once"`,
	})
	if n := strings.Count(calls, " update "); n != 3 {
		t.Errorf("%d updates, want 3:\n%s", n, calls)
	}
	if n := strings.Count(calls, " install "); n != 1 {
		t.Errorf("%d installs, want 1:\n%s", n, calls)
	}
	if strings.Contains(out, "ERROR") || strings.Contains(out, "Could not get lock") {
		t.Errorf("a successful install printed errors:\n%s", out)
	}
}

func TestTmuxInstallGivesUpOnStuckListsLock(t *testing.T) {
	out, calls := runTmuxInstall(t, map[string]string{
		"apt-get": listsLocked,
		"sudo":    `exec "$@"`,
		"sleep":   "",
	})
	// 300s in all, not per attempt.
	if n := strings.Count(calls, "sleep 5\n"); n != 60 {
		t.Errorf("slept %d times, want 60", n)
	}
	if !strings.Contains(out, "ERROR: failed to install tmux\n") {
		t.Errorf("no error line:\n%s", out)
	}
}

func TestTmuxInstallFailurePrintsAptErrors(t *testing.T) {
	out, _ := runTmuxInstall(t, map[string]string{
		"apt-get": `case "$*" in *update*) echo "W: stale repo" >&2;; *) echo "E: Unable to locate package tmux" >&2;; esac; exit 100`,
	})
	_, after, ok := strings.Cut(out, "ERROR: failed to install tmux\n")
	if !ok {
		t.Fatalf("no error line:\n%s", out)
	}
	for _, want := range []string{"W: stale repo", "E: Unable to locate package tmux"} {
		if !strings.Contains(after, want) {
			t.Errorf("%q not printed after the error line:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "launched\n") {
		t.Errorf("what follows the snippet did not run:\n%s", out)
	}
}

func TestTmuxInstallFallsBackPastApt(t *testing.T) {
	out, calls := runTmuxInstall(t, map[string]string{"apk": ""})
	if calls != "apk add tmux\n" || strings.Contains(out, "ERROR") {
		t.Fatalf("out %q, calls %q", out, calls)
	}
}
