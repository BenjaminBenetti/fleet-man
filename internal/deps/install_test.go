package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPackageScriptUsesTheFamilysManager(t *testing.T) {
	cases := []struct {
		id     string
		family Family
		want   []string
	}{
		{IDTmux, FamilyDebian, []string{"apt-get update\n", "apt-get install -y tmux"}},
		{IDTmux, FamilyFedora, []string{"dnf install -y tmux"}},
		{IDTmux, FamilyRHEL, []string{"dnf install -y tmux"}},
		{IDTmux, FamilyArch, []string{"pacman -Syu --needed --noconfirm tmux"}},
		{IDTmux, FamilySUSE, []string{"zypper --non-interactive install --no-recommends tmux"}},
		{IDGH, FamilyArch, []string{"github-cli"}},
		{IDDocker, FamilyDebian, []string{"apt-get install -y docker.io", "docker-buildx ||", `usermod -aG docker "$1"`, "systemctl enable --now docker"}},
		{IDDocker, FamilyFedora, []string{"dnf install -y moby-engine", "groupadd docker"}},
	}
	for _, c := range cases {
		script, ok := packageScript(c.id, c.family)
		if !ok {
			t.Errorf("%s on %s: no script", c.id, c.family)
			continue
		}
		if !strings.HasPrefix(script, scriptHead) {
			t.Errorf("%s on %s: doesn't start with the head", c.id, c.family)
		}
		for _, w := range c.want {
			if !strings.Contains(script, w) {
				t.Errorf("%s on %s: script lacks %q:\n%s", c.id, c.family, w, script)
			}
		}
	}
	for _, c := range []struct {
		id     string
		family Family
	}{{IDDocker, FamilyRHEL}, {IDGH, FamilyRHEL}, {IDCoder, FamilyDebian}, {IDDevcontainer, FamilyDebian}, {IDTmux, FamilyNone}} {
		if _, ok := packageScript(c.id, c.family); ok {
			t.Errorf("%s on %q: a package script", c.id, c.family)
		}
	}
}

func TestScriptsRunInSh(t *testing.T) {
	for id := range packages {
		for family := range packages[id] {
			script, _ := packageScript(id, family)
			if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
				t.Errorf("%s on %s: %v\n%s", id, family, err, out)
			}
		}
	}
	scripts := []string{npmScript("/opt/node dir/bin/npm")}
	for _, f := range []Family{FamilyDebian, FamilyFedora, FamilyRHEL, FamilyArch, FamilySUSE} {
		scripts = append(scripts, nodeScript(f, "node-v1-linux-x64"))
	}
	for _, script := range scripts {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("%v\n%s\n%s", err, out, script)
		}
	}
}

func TestSummary(t *testing.T) {
	if runtime.GOOS != "linux" {
		if _, ok := Summary(IDTmux, System{Family: FamilyDebian}); ok {
			t.Error("a summary off Linux")
		}
		return
	}
	if got, ok := Summary(IDTmux, System{Family: FamilyDebian}); !ok || got != "As root: apt-get installs tmux" {
		t.Errorf("tmux: %q %v", got, ok)
	}
	if got, ok := Summary(IDDocker, System{Family: FamilyArch}); !ok || !strings.Contains(got, "docker group") || !strings.Contains(got, "updates the system") {
		t.Errorf("docker: %q %v", got, ok)
	}
	if got, ok := Summary(IDDevcontainer, System{Family: FamilySUSE}); !ok || !strings.Contains(got, nodeVersion) {
		t.Errorf("devcontainer: %q %v", got, ok)
	}
	for _, c := range []struct {
		id  string
		sys System
	}{{IDTmux, System{}}, {IDCoder, System{Family: FamilyDebian}}, {IDDocker, System{Family: FamilyRHEL}}} {
		if got, ok := Summary(c.id, c.sys); ok {
			t.Errorf("%s on %q: %q", c.id, c.sys.Family, got)
		}
	}
}

// exitErr is a real *exec.ExitError with code.
func exitErr(t *testing.T, code string) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+code).Run()
	if err == nil {
		t.Fatal("no error")
	}
	return err
}

func TestPkexecError(t *testing.T) {
	if err := pkexecError(exitErr(t, "126"), ""); !errors.Is(err, ErrCancelled) {
		t.Errorf("126: %v", err)
	}
	if err := pkexecError(exitErr(t, "127"), "Error executing command as another user: No authentication agent found."); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("no agent: %v", err)
	}
	if err := pkexecError(exitErr(t, "127"), "Error executing command as another user: Not authorized"); err == nil || !strings.Contains(err.Error(), "may not run commands as root") {
		t.Errorf("not authorized: %v", err)
	}
	if err := pkexecError(exitErr(t, "100"), "E: Unable to locate package"); err == nil || errors.Is(err, ErrNoPrompt) {
		t.Errorf("apt failure: %v", err)
	}
	if err := pkexecError(nil, ""); err != nil {
		t.Errorf("success: %v", err)
	}
}

// rootCall is what Install asked runAsRoot to run.
type rootCall struct {
	script string
	args   []string
}

// stubInstall stubs root: it answers with rootErr. Install must never open
// a terminal window of its own.
func stubInstall(t *testing.T, rootErr error) *[]rootCall {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Install installs on Linux only")
	}
	var calls []rootCall
	oldRoot, oldTerm := runAsRoot, openTerminal
	runAsRoot = func(_ context.Context, script string, args []string, out io.Writer) error {
		calls = append(calls, rootCall{script, args})
		_, _ = io.WriteString(out, "ran\n")
		return rootErr
	}
	openTerminal = func(argv []string) error {
		t.Errorf("Install opened a terminal window: %q", argv)
		return nil
	}
	t.Cleanup(func() { runAsRoot, openTerminal = oldRoot, oldTerm })
	return &calls
}

func TestInstallRunsThePackageScriptAsRoot(t *testing.T) {
	calls := stubInstall(t, nil)
	stubSystem(t, "ID=fedora", "dnf")
	res, err := Install(context.Background(), IDTmux, io.Discard)
	if err != nil || res.Terminal != nil {
		t.Fatalf("Install: %+v %v", res, err)
	}
	if len(*calls) != 1 || !strings.Contains((*calls)[0].script, "dnf install -y tmux") || len((*calls)[0].args) != 1 {
		t.Errorf("root ran %+v", *calls)
	}
}

func TestInstallLeavesATerminalCommandWithoutAPrompt(t *testing.T) {
	stubInstall(t, ErrNoPrompt)
	stubSystem(t, "ID=ubuntu\nID_LIKE=debian", "apt-get")
	res, err := Install(context.Background(), IDGH, io.Discard)
	if err != nil || res.Terminal == nil {
		t.Fatalf("Install: %+v %v", res, err)
	}
	term := res.Terminal
	t.Cleanup(func() { _ = os.RemoveAll(term.Dir) })
	if len(term.Argv) != 2 || term.Argv[0] != "/bin/sh" || filepath.Dir(term.Argv[1]) != term.Dir {
		t.Fatalf("argv %q, dir %s", term.Argv, term.Dir)
	}
	run, err := os.ReadFile(term.Argv[1])
	if err != nil {
		t.Fatal(err)
	}
	if want := "sudo /bin/sh '" + filepath.Join(term.Dir, "install.sh") + "'"; !strings.Contains(string(run), want) {
		t.Errorf("run.sh lacks %q:\n%s", want, run)
	}
	if strings.Contains(string(run), "read ") {
		t.Errorf("run.sh waits for Enter:\n%s", run)
	}
	if script, _ := os.ReadFile(filepath.Join(term.Dir, "install.sh")); !strings.Contains(string(script), "apt-get install -y gh") {
		t.Errorf("install.sh:\n%s", script)
	}
}

// TestSudoScriptEndsWithTheInstallsStatus runs the terminal's script with a
// sudo that runs its command as it is.
func TestSudoScriptEndsWithTheInstallsStatus(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		script string
		code   int
		says   string
	}{
		{`[ "$1" = me ] && echo installing`, 0, "tool is installed."},
		{"exit 3", 3, "The install failed"},
	} {
		dir := t.TempDir()
		argv, err := sudoScript(dir, "tool", c.script, []string{"me"})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		out, err := cmd.CombinedOutput()
		code := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != c.code || !strings.Contains(string(out), c.says) {
			t.Errorf("%q: exit %d, want %d; said:\n%s", c.script, code, c.code, out)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%q: left %s: %v", c.script, dir, err)
		}
	}
}

func TestInstallKeepsOtherFailures(t *testing.T) {
	stubInstall(t, ErrCancelled)
	stubSystem(t, "ID=arch", "pacman")
	if _, err := Install(context.Background(), IDTmux, io.Discard); !errors.Is(err, ErrCancelled) {
		t.Errorf("Install: %v", err)
	}
}

func TestInstallRefusesWhatItCantInstall(t *testing.T) {
	stubInstall(t, nil)
	stubSystem(t, "ID=rocky\nID_LIKE=\"rhel centos fedora\"", "dnf")
	if _, err := Install(context.Background(), IDDocker, io.Discard); err == nil || !strings.Contains(err.Error(), "docs.docker.com") {
		t.Errorf("docker on Rocky: %v", err)
	}
	if _, err := Install(context.Background(), "nope", io.Discard); err == nil {
		t.Error("an unknown tool")
	}
}

func TestInstallFetchesNodeWhenThereIsNone(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the stub release is amd64's")
	}
	calls := stubInstall(t, nil)
	stubSystem(t, "ID=ubuntu\nID_LIKE=debian", "apt-get")
	sum := sha256.Sum256([]byte("tarball"))
	serveNode(t, "tarball", hex.EncodeToString(sum[:]))
	if _, err := Install(context.Background(), IDDevcontainer, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("root ran %+v", *calls)
	}
	c := (*calls)[0]
	if len(c.args) != 2 || !strings.HasSuffix(c.args[1], ".tar.gz") {
		t.Errorf("args %v", c.args)
	}
	for _, want := range []string{"libatomic1", "-C /usr/local --strip-components=1", "version=$(/usr/local/bin/node --version)", "/usr/local/bin/npm install -g --no-update-notifier --no-fund --no-audit @devcontainers/cli"} {
		if !strings.Contains(c.script, want) {
			t.Errorf("script lacks %q:\n%s", want, c.script)
		}
	}
	if _, err := os.Stat(c.args[1]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the tarball outlived the install: %v", err)
	}
}
