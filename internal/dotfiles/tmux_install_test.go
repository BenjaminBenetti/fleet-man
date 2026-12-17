package dotfiles

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sandbox is a place to run the snippets in: a PATH of fake commands and the
// few real tools the snippets need, a home, a temp directory and a /proc.
type sandbox struct {
	t   *testing.T
	dir string
	// alive is the write end of a pipe that every process the sandbox starts
	// has on aliveFD, and passes on to its own, detached or not. gone, the
	// read end, is at EOF once they have all exited.
	alive, gone *os.File
}

// aliveFD is above 9, so no sh script can redirect or close it by number.
const aliveFD = 10

// reapWait bounds how long the end of a test waits for the sandbox's
// processes to exit, once it has told them to (see reap).
const reapWait = 30 * time.Second

// newSandbox makes one with the given fakes (name to sh body). Each logs its
// calls. The user is root, and only sleep makes time pass.
func newSandbox(t *testing.T, fakes map[string]string) *sandbox {
	t.Helper()
	b := &sandbox{t: t, dir: t.TempDir()}
	var err error
	if b.gone, b.alive, err = os.Pipe(); err != nil {
		t.Fatal(err)
	}
	// Before the temp directory is removed, and after the test's own cleanup,
	// registered later, has told whatever still runs to end.
	t.Cleanup(b.reap)
	for _, d := range []string{"bin", "home", "tmp", "proc"} {
		if err := os.Mkdir(b.path(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"sh", "cat", "chmod", "mkdir", "rm", "tail", "touch"} {
		b.tool(tool)
	}
	b.mktemp()
	if err := os.WriteFile(b.path("clock"), []byte("1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"id": "echo 0", "date": `cat "$BOX/clock"`, "sleep": passTime} {
		if _, ok := fakes[name]; !ok {
			b.fake(name, body)
		}
	}
	for name, body := range fakes {
		b.fake(name, body)
	}
	return b
}

// reap waits for every process of the sandbox to exit: an install that
// outlived the command that started it must not write into the sandbox while
// it is being removed, nor wait on in a sandbox that is gone.
func (b *sandbox) reap() {
	b.t.Helper()
	_ = b.alive.Close()
	defer b.gone.Close()
	if err := b.gone.SetReadDeadline(time.Now().Add(reapWait)); err != nil {
		b.t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, b.gone); err != nil {
		b.t.Errorf("the sandbox's processes have not exited %s after the test: %v", reapWait, err)
	}
}

func (b *sandbox) path(elem ...string) string {
	return filepath.Join(append([]string{b.dir}, elem...)...)
}

// tool puts a real tool on PATH.
func (b *sandbox) tool(name string) {
	b.t.Helper()
	real, err := exec.LookPath(name)
	if err != nil {
		b.t.Skipf("needs %s", name)
	}
	_ = os.Remove(b.path("bin", name))
	if err := os.Symlink(real, b.path("bin", name)); err != nil {
		b.t.Fatal(err)
	}
}

// mktemp puts the real mktemp on PATH, making the install's private directory
// in the sandbox's temp directory. Given no template, macOS's mktemp uses the
// user's temp directory (_CS_DARWIN_USER_TEMP_DIR) rather than TMPDIR, so the
// wrapper passes one, after checking that the install still calls it as
// mktemp -d.
func (b *sandbox) mktemp() {
	b.t.Helper()
	real, err := exec.LookPath("mktemp")
	if err != nil {
		b.t.Skip("needs mktemp")
	}
	script := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = -d ] || { echo \"sandbox: mktemp $*, want mktemp -d\" >&2; exit 2; }\nexec %s -d %s\n",
		ShQuote(real), ShQuote(b.path("tmp", "tmp.XXXXXX")))
	if err := os.WriteFile(b.path("bin", "mktemp"), []byte(script), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *sandbox) fake(name, body string) {
	b.t.Helper()
	log := ""
	if name != "id" && name != "date" {
		log = "echo \"" + name + " $*\" >>\"$BOX/calls\"\n"
	}
	if err := os.WriteFile(b.path("bin", name), []byte("#!/bin/sh\n"+log+body+"\n"), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

// process puts one in /proc, as a child of parent.
func (b *sandbox) process(pid, parent int, name, state, nested string) {
	b.t.Helper()
	dir := b.path("proc", fmt.Sprint(pid))
	status := fmt.Sprintf("Name:\t%s\nState:\t%s (x)\nPPid:\t%d\nNSpid:\t%d%s\n", name, state, parent, pid, nested)
	if err := os.Mkdir(dir, 0o755); err != nil {
		b.t.Fatal(err)
	}
	for file, text := range map[string]string{"comm": name + "\n", "status": status} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
}

// command is script in the sandbox, run by shell.
func (b *sandbox) command(shell, script string) *exec.Cmd {
	cmd := exec.Command(shell, "-c", strings.ReplaceAll(script, "/proc/", b.path("proc")+"/"))
	cmd.Env = []string{"PATH=" + b.path("bin"), "HOME=" + b.path("home"), "TMPDIR=" + b.path("tmp"), "BOX=" + b.dir}
	cmd.ExtraFiles = make([]*os.File, aliveFD-2)
	cmd.ExtraFiles[aliveFD-3] = b.alive
	return cmd
}

// install runs TmuxEnsureInstalled and returns its output and the calls.
func (b *sandbox) install() (out, calls string) {
	b.t.Helper()
	raw, err := b.command("/bin/sh", TmuxEnsureInstalled+"echo launched").CombinedOutput()
	if err != nil || !strings.HasSuffix(string(raw), "launched\n") {
		b.t.Fatalf("snippet: %v\n%s", err, raw)
	}
	if left, _ := os.ReadDir(b.path("tmp")); len(left) != 0 {
		b.t.Errorf("left %s in the temp directory", left[0].Name())
	}
	return string(raw), b.calls()
}

func (b *sandbox) calls() string {
	raw, _ := os.ReadFile(b.path("calls"))
	return strings.ReplaceAll(string(raw), b.path("tmp")+"/", "TMP/")
}

// aptSteps are the calls of apt-get in calls, by what they do.
func aptSteps(calls string) string {
	var steps []string
	for _, call := range strings.Split(calls, "\n") {
		switch {
		case !strings.HasPrefix(call, "apt-get "):
		case !strings.HasPrefix(call, "apt-get -c TMP/"):
			steps = append(steps, "SHARED")
		case strings.HasSuffix(call, " -o Debug::NoLocking=1 install -y -qq --download-only tmux"):
			steps = append(steps, "fetch")
		case strings.HasSuffix(call, " update -qq"):
			steps = append(steps, "update")
		case strings.HasSuffix(call, "/apt.conf install -y -qq tmux"):
			steps = append(steps, "install")
		default:
			steps = append(steps, call)
		}
	}
	return strings.Join(steps, " ")
}

const (
	// emptyLists is an apt-get whose shared lists are empty.
	emptyLists = `case "$*" in *download-only*) grep -q Dir::State::lists "$2" || { echo "E: Unable to locate package tmux" >&2; exit 100; };; esac`
	// dpkgLocked is an apt-get that always finds dpkg's lock taken.
	dpkgLocked = `case "$*" in *"apt.conf install"*) echo "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 9025 (apt-get)" >&2; exit 100;; esac`
)

func TestTmuxInstallSkippedWhenPresent(t *testing.T) {
	b := newSandbox(t, map[string]string{"tmux": "", "apt-get": "", "flock": ""})
	if out, calls := b.install(); out != "launched\n" || calls != "" {
		t.Fatalf("out %q, calls %q", out, calls)
	}
}

// An apt-get update of the shared lists, or its hook in Docker's images, breaks
// an install that is under way. The whole install keeps to its own directory.
func TestTmuxInstallLeavesSharedAptStateAlone(t *testing.T) {
	b := newSandbox(t, map[string]string{"apt-get": `cp "$2" "$BOX/conf"; ` + emptyLists})
	b.tool("cp")
	b.tool("grep")
	out, calls := b.install()
	if got := aptSteps(calls); got != "fetch update fetch install" {
		t.Errorf("apt-get steps %q:\n%s", got, calls)
	}
	conf, _ := os.ReadFile(b.path("conf"))
	for _, want := range []string{"#clear APT::Update::Post-Invoke;\n", `Dir::Cache "` + b.path("tmp"), `Dir::State::lists "` + b.path("tmp")} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("no %q in apt's config:\n%s", want, conf)
		}
	}
	if strings.Contains(out, "E:") || strings.Contains(out, "ERROR") {
		t.Errorf("a successful install printed errors:\n%s", out)
	}
}

func TestTmuxInstallUsesSharedListsThatHaveTmux(t *testing.T) {
	_, calls := newSandbox(t, map[string]string{"apt-get": ""}).install()
	if got := aptSteps(calls); got != "fetch install" {
		t.Errorf("apt-get steps %q:\n%s", got, calls)
	}
}

func TestTmuxInstallAsUser(t *testing.T) {
	fakes := map[string]string{"apt-get": "", "id": "echo 1000", "sudo": `exec "$@"`}
	_, calls := newSandbox(t, fakes).install()
	if strings.Count(calls, "sudo apt-get ") != 2 || aptSteps(calls) != "fetch install" {
		t.Errorf("calls:\n%s", calls)
	}
	delete(fakes, "sudo")
	out, calls := newSandbox(t, fakes).install()
	if calls != "" || !strings.Contains(out, "ERROR: failed to install tmux\napt-get needs root, and this user has no sudo\n") {
		t.Errorf("without sudo: calls %q, out:\n%s", calls, out)
	}
}

// passTime is a sleep on the sandbox's clock.
const passTime = `read -r now <"$BOX/clock"; echo $((now+$1)) >"$BOX/clock"; `

// onSleep is a sleep that runs the nth of steps on its nth call.
func onSleep(steps ...string) string {
	body := passTime + `echo x >>"$BOX/slept"; n=0; while read -r _; do n=$((n+1)); done <"$BOX/slept"; case $n in `
	for i, step := range steps {
		body += fmt.Sprintf("%d) %s;; ", i+1, step)
	}
	return body + "esac"
}

// Between two steps of a script dpkg's lock is free, but not for the taking:
// the next apt-get would fail.
func TestTmuxInstallWaitsForScriptBetweenItsSteps(t *testing.T) {
	b := newSandbox(t, map[string]string{"apt-get": "", "sleep": onSleep(
		`rm -r "$BOX/proc/60"`, `:`, `mv "$BOX/next" "$BOX/proc/61"`, `rm -r "$BOX/proc/61"`, `rm -r "$BOX/proc/50"`)})
	b.tool("mv")
	b.process(50, 0, "sh", "S", "")
	b.process(55, 50, "sudo", "S", "")
	b.process(60, 55, "apt-get", "S", "")
	b.process(61, 50, "dpkg", "R", "")
	if err := os.Rename(b.path("proc", "61"), b.path("next")); err != nil {
		t.Fatal(err)
	}
	out, calls := b.install()
	before, _, _ := strings.Cut(calls, "apt.conf install")
	if n := strings.Count(before, "sleep 1\n"); n != 5 || strings.Count(calls, "sleep") != 5 {
		t.Errorf("installed after %d of the script's 5 seconds:\n%s", n, calls)
	}
	if strings.Count(out, "Waiting for another package install") != 1 {
		t.Errorf("out:\n%s", out)
	}
}

// A launch in the middle of such a pause sees no apt at all, only its traces.
func TestTmuxInstallWaitsAfterRecentApt(t *testing.T) {
	b := newSandbox(t, map[string]string{"apt-get": "", "find": `[ -e "$BOX/old" ] || echo /var/lib/dpkg/status`,
		"sleep": onSleep(`:`, `mv "$BOX/next" "$BOX/proc/60"`, `rm -r "$BOX/proc/60"`, `:`, `rm -r "$BOX/proc/50"`)})
	b.tool("mv")
	b.process(50, 0, "sh", "S", "")
	b.process(60, 50, "apt-get", "S", "")
	if err := os.Rename(b.path("proc", "60"), b.path("next")); err != nil {
		t.Fatal(err)
	}
	if _, calls := b.install(); strings.Count(calls, "sleep 1\n") != 5 {
		t.Errorf("calls:\n%s", calls)
	}

	b = newSandbox(t, map[string]string{"apt-get": "", "find": `[ -e "$BOX/old" ] || echo /var/lib/dpkg/status`, "sleep": onSleep(":", `: >"$BOX/old"`)})
	if _, calls := b.install(); strings.Count(calls, "sleep 1\n") != 2 {
		t.Errorf("waited on when the traces are old:\n%s", calls)
	}

	// Those the dotfiles left are no one else's.
	b = newSandbox(t, map[string]string{"apt-get": "", "find": ""})
	b.touch("home/.fleet/setup.done")
	if _, calls := b.install(); !strings.Contains(calls, " -newer "+b.path("home", ".fleet", "setup.done")+"\n") {
		t.Errorf("calls:\n%s", calls)
	}
}

// A shell somebody ran apt in stays; it must not hold up the launch for long.
func TestTmuxInstallGoesOnWhenAptStaysQuiet(t *testing.T) {
	b := newSandbox(t, map[string]string{"apt-get": "", "sleep": onSleep(`rm -r "$BOX/proc/60"`)})
	b.process(50, 1, "bash", "S", "")
	b.process(60, 50, "apt", "S", "")
	if _, calls := b.install(); strings.Count(calls, "sleep 1\n") != 1+aptQuiet {
		t.Errorf("calls:\n%s", calls)
	}
}

func TestTmuxInstallIgnoresDeadAndNestedApt(t *testing.T) {
	b := newSandbox(t, map[string]string{"apt-get": ""})
	b.process(60, 1, "apt-get", "Z", "")
	b.process(61, 1, "apt-get", "S", "\t7")
	b.process(62, 1, "apt-cacher", "S", "")
	if out, calls := b.install(); strings.Contains(calls, "sleep") {
		t.Errorf("waited:\n%s%s", calls, out)
	}
}

func TestTmuxInstallRetriesWhileDpkgIsLocked(t *testing.T) {
	b := newSandbox(t, map[string]string{
		"apt-get": `[ -e "$BOX/free" ] || { ` + dpkgLocked + `; }`,
		"sleep":   onSleep(":", `: >"$BOX/free"`),
	})
	out, calls := b.install()
	if got := aptSteps(calls); got != "fetch install install install" {
		t.Errorf("apt-get steps %q:\n%s", got, calls)
	}
	if strings.Contains(out, "ERROR") || strings.Contains(out, "Could not get lock") {
		t.Errorf("a successful install printed errors:\n%s", out)
	}
}

func TestTmuxInstallGivesUpOnStuckInstalls(t *testing.T) {
	for _, visible := range []bool{false, true} {
		b := newSandbox(t, map[string]string{"apt-get": dpkgLocked})
		if visible {
			b.process(60, 1, "apt-get", "S", "")
		}
		out, calls := b.install()
		if slept := strings.Count(calls, "sleep 1\n") + 5*strings.Count(calls, "sleep 5\n"); slept != tmuxInstallWait {
			t.Errorf("visible=%v: waited %ds, want %d", visible, slept, tmuxInstallWait)
		}
		if !strings.Contains(out, "ERROR: failed to install tmux\nE: Could not get lock ") {
			t.Errorf("visible=%v: no error:\n%s", visible, out)
		}
	}
}

func TestTmuxInstallFailurePrintsAptErrors(t *testing.T) {
	// update warns, and exits 0, when it has no network.
	out, _ := newSandbox(t, map[string]string{
		"apt-get": `case "$*" in *update*) echo "W: Failed to fetch InRelease" >&2; exit 0;; *) echo "E: Unable to locate package tmux" >&2;; esac; exit 100`,
	}).install()
	const want = "ERROR: failed to install tmux\nW: Failed to fetch InRelease\nE: Unable to locate package tmux\nlaunched\n"
	if !strings.HasSuffix(out, want) {
		t.Fatalf("out:\n%swant at its end:\n%s", out, want)
	}
}

func TestTmuxInstallFallsBackPastApt(t *testing.T) {
	out, calls := newSandbox(t, map[string]string{"apk": ""}).install()
	if calls != "apk add tmux\n" || strings.Contains(out, "ERROR") {
		t.Fatalf("out %q, calls %q", out, calls)
	}
}

// The coder and codespaces backends hand the snippet to the login shell.
func TestTmuxInstallInLoginShells(t *testing.T) {
	for _, name := range []string{"bash", "dash", "zsh"} {
		shell, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		b := newSandbox(t, map[string]string{"apt-get": ""})
		out, err := b.command(shell, TmuxEnsureInstalled+"echo launched").CombinedOutput()
		if err != nil || aptSteps(b.calls()) != "fetch install" || !strings.HasSuffix(string(out), "launched\n") {
			t.Errorf("%s: %v\n%s%s", name, err, out, b.calls())
		}
	}
}
