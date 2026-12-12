package deps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeTool writes an executable to dir that says its name and arguments,
// and what brewEnv set.
func fakeTool(t *testing.T, dir, name, then string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\necho \"" + name + " $* [$HOMEBREW_NO_ASK]\"\n" + then + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDetectMac(t *testing.T) {
	oldLook, oldBin := lookPath, homebrewBin
	t.Cleanup(func() { lookPath, homebrewBin = oldLook, oldBin })
	brew := fakeTool(t, t.TempDir(), "brew", "")
	for name, c := range map[string]struct {
		onPath, homebrew, goarch string
		brew                     string
		family                   Family
	}{
		"on the PATH":        {"/opt/brew/bin/brew", "", "arm64", "/opt/brew/bin/brew", FamilyMac},
		"off the PATH":       {"", brew, "arm64", brew, FamilyMac},
		"an Intel one first": {"/usr/local/bin/brew", brew, "arm64", brew, FamilyMac},
		"an Intel one alone": {"/usr/local/bin/brew", "", "arm64", "", FamilyMac},
		"none":               {"", "", "arm64", "", FamilyMac},
		"an Intel Mac":       {"", "", "amd64", "", FamilyNone},
	} {
		lookPath = func(string) (string, error) {
			if c.onPath == "" {
				return "", errors.New("not found")
			}
			return c.onPath, nil
		}
		homebrewBin = c.homebrew
		if sys := detectMac(c.goarch); sys.Brew != c.brew || sys.Family != c.family {
			t.Errorf("%s: brew %q, family %q; want %q, %q", name, sys.Brew, sys.Family, c.brew, c.family)
		}
	}
}

func TestFindEngine(t *testing.T) {
	all, own := t.TempDir(), t.TempDir()
	if got := findEngine([]string{all, own}); got != (App{}) {
		t.Errorf("empty folders: %+v", got)
	}
	orb := filepath.Join(own, "OrbStack.app")
	if err := os.Mkdir(orb, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findEngine([]string{all, own}); got != (App{"OrbStack", orb}) {
		t.Errorf("OrbStack in the home: %+v", got)
	}
}

func TestMacSummary(t *testing.T) {
	with := System{Family: FamilyMac, Brew: "/opt/homebrew/bin/brew"}
	engine := System{Family: FamilyMac, Engine: App{"OrbStack", "/Applications/OrbStack.app"}}
	for _, c := range []struct {
		id     string
		sys    System
		want   string
		starts bool
	}{
		{IDTmux, with, "Runs brew install tmux", false},
		{IDDevcontainer, with, "Runs brew install devcontainer", false},
		{IDCoder, with, "Runs brew install coder", false},
		{IDGH, System{Family: FamilyMac}, "Installs Homebrew (brew.sh), then runs brew install gh", false},
		{IDDocker, with, "Runs brew install --cask docker-desktop and opens Docker Desktop", false},
		{IDDocker, engine, "Opens OrbStack", true},
		{IDTmux, engine, "Installs Homebrew (brew.sh), then runs brew install tmux", false},
	} {
		if got, ok := Summary(c.id, c.sys); !ok || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.id, got, ok, c.want)
		}
		if got := Starts(c.id, c.sys); got != c.starts {
			t.Errorf("%s: Starts = %v", c.id, got)
		}
	}
	for _, d := range definitions() {
		if _, ok := Summary(d.ID, with); !ok {
			t.Errorf("Homebrew doesn't install %s", d.ID)
		}
		if _, ok := Summary(d.ID, System{ID: "macos"}); ok {
			t.Errorf("an Intel Mac installs %s", d.ID)
		}
	}
}

func TestInstallRunsBrewAsThisUser(t *testing.T) {
	calls := 0
	old := runAsRoot
	runAsRoot = func(context.Context, string, []string, io.Writer) error { calls++; return nil }
	t.Cleanup(func() { runAsRoot = old })
	var out bytes.Buffer
	sys := System{Family: FamilyMac, Brew: fakeTool(t, t.TempDir(), "brew", "")}
	res, err := installOn(context.Background(), sys, IDTmux, &out)
	if err != nil || res.Terminal != nil || calls != 0 {
		t.Fatalf("install: %+v %v, %d calls as root", res, err, calls)
	}
	if want := "$ brew install tmux\nbrew install tmux [1]\n"; out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}
	sys.Brew = fakeTool(t, t.TempDir(), "brew", "exit 1")
	if _, err := installOn(context.Background(), sys, IDTmux, &out); err == nil || !strings.Contains(err.Error(), "the install failed") {
		t.Errorf("a brew that fails: %v", err)
	}
}

func TestInstallOpensTheDockerAppThatsThere(t *testing.T) {
	bin := t.TempDir()
	fakeTool(t, bin, "open", "")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	var out bytes.Buffer
	sys := System{Family: FamilyMac, Brew: "/nowhere/brew", Engine: App{"Docker Desktop", "/Applications/Docker.app"}}
	res, err := installOn(context.Background(), sys, IDDocker, &out)
	if err != nil || res.Terminal != nil || !strings.Contains(out.String(), "Opening Docker Desktop") {
		t.Errorf("install: %+v %v\n%s", res, err, out.String())
	}

	fakeTool(t, bin, "open", "exit 1")
	fakeTool(t, bin, "pgrep", "exit 0")
	if _, err := installOn(context.Background(), sys, IDDocker, &out); err != nil {
		t.Errorf("an app on its way up: %v", err)
	}
	fakeTool(t, bin, "pgrep", "exit 1")
	if _, err := installOn(context.Background(), sys, IDDocker, &out); err == nil || !strings.Contains(err.Error(), "didn't open: exit status 1: open /Applications/Docker.app") {
		t.Errorf("an open that fails: %v", err)
	}

	// macOS asking the user to confirm the app holds open up.
	old := openGrace
	openGrace = 50 * time.Millisecond
	t.Cleanup(func() { openGrace = old })
	fakeTool(t, bin, "open", "exec sleep 5")
	start := time.Now()
	if _, err := installOn(context.Background(), sys, IDDocker, &out); err != nil || time.Since(start) > 3*time.Second {
		t.Errorf("an open that waits: %v after %v", err, time.Since(start))
	}
}

// runTerminal runs what an install left for a terminal, with bin first on
// the PATH.
func runTerminal(t *testing.T, res Result, err error, bin string) (string, error) {
	t.Helper()
	if err != nil || res.Terminal == nil {
		t.Fatalf("install: %+v %v", res, err)
	}
	cmd := exec.Command(res.Terminal.Argv[0], res.Terminal.Argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	if _, serr := os.Stat(res.Terminal.Dir); !os.IsNotExist(serr) {
		t.Errorf("left %s: %v", res.Terminal.Dir, serr)
	}
	return string(out), err
}

func TestInstallLeavesDockerDesktopToATerminal(t *testing.T) {
	bin := t.TempDir()
	apps, opened := t.TempDir(), filepath.Join(t.TempDir(), "opened")
	old := applicationsDirs
	applicationsDirs = func() []string { return []string{filepath.Join(apps, "none"), apps} }
	t.Cleanup(func() { applicationsDirs = old })
	if err := os.Mkdir(filepath.Join(apps, "Docker.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	// macOS asking the user to confirm the app holds open up.
	fakeTool(t, bin, "open", `echo "$1" > "`+opened+`"; exec sleep 5`)
	start := time.Now()
	sys := System{Family: FamilyMac, Brew: fakeTool(t, bin, "brew", "")}
	res, err := installOn(context.Background(), sys, IDDocker, io.Discard)
	out, err := runTerminal(t, res, err, bin)
	if err != nil || !strings.Contains(out, "brew install --cask docker-desktop [1]") || !strings.Contains(out, "docker is installed.") || strings.Contains(out, "installing Homebrew") {
		t.Errorf("%v\n%s", err, out)
	}
	if took := time.Since(start); took > 3*time.Second || !strings.Contains(out, "Docker Desktop is opening") {
		t.Errorf("waited %v for Docker Desktop to open\n%s", took, out)
	}
	for range 100 {
		if got, _ := os.ReadFile(opened); string(got) == filepath.Join(apps, "Docker.app")+"\n" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("Docker Desktop wasn't opened")
}

func TestInstallBringsHomebrewFirst(t *testing.T) {
	bin := t.TempDir()
	old := homebrewBin
	homebrewBin = filepath.Join(bin, "new brew")
	t.Cleanup(func() { homebrewBin = old })
	// curl -fsSL URL -o FILE "downloads" an installer that makes brew.
	fakeTool(t, bin, "curl", `printf '%s\n' 'printf "#!/bin/sh\necho brew \$* \$HOMEBREW_NO_ASK\n" > "`+homebrewBin+`"; chmod +x "`+homebrewBin+`"' > "$4"`)
	res, err := installOn(context.Background(), System{Family: FamilyMac}, IDTmux, io.Discard)
	out, err := runTerminal(t, res, err, bin)
	if err != nil || !strings.Contains(out, "curl -fsSL "+homebrewInstaller) || !strings.Contains(out, "brew install tmux 1\n") || !strings.Contains(out, "tmux is installed.") {
		t.Errorf("%v\n%s", err, out)
	}

	// Without Homebrew nothing is installed, and the terminal says so.
	_ = os.Remove(homebrewBin)
	fakeTool(t, bin, "curl", "exit 22")
	res, err = installOn(context.Background(), System{Family: FamilyMac}, IDTmux, io.Discard)
	out, err = runTerminal(t, res, err, bin)
	if err == nil || !strings.Contains(out, "The install failed") || strings.Contains(out, "brew install") {
		t.Errorf("no download: %v\n%s", err, out)
	}
}
