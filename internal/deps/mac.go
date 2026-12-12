package deps

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// formulas are the Homebrew packages of the tools it installs on macOS.
// Docker comes as a cask, an app: dockerCask.
var formulas = map[string]string{
	IDDevcontainer: "devcontainer",
	IDTmux:         "tmux",
	IDGH:           "gh",
	IDCoder:        "coder",
}

const dockerCask = "docker-desktop"

// homebrewInstaller is the script https://brew.sh has people run.
const homebrewInstaller = "https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh"

// homebrewBin is brew on Apple Silicon; a seam for tests.
var homebrewBin = "/opt/homebrew/bin/brew"

// brewEnv keeps brew from asking whether to go on (Install is the answer)
// and from printing hints about its settings.
var brewEnv = []string{"HOMEBREW_NO_ASK=1", "HOMEBREW_NO_ENV_HINTS=1"}

// App is an application on macOS.
type App struct{ Name, Path string }

// engineApps are the apps that run a Docker daemon on macOS, by their
// folder's name in an Applications folder.
var engineApps = []App{
	{"Docker Desktop", "Docker.app"},
	{"OrbStack", "OrbStack.app"},
	{"Rancher Desktop", "Rancher Desktop.app"},
}

// detectMac describes this Mac. Homebrew runs on Apple Silicon alone (its
// installer refuses Intel, and it has no packages for it), so an Intel Mac
// gets no Family.
func detectMac(goarch string) System {
	sys := System{ID: "macos", Name: "macOS", Brew: findBrew(), Engine: findEngine(applicationsDirs())}
	if goarch == "arm64" {
		sys.Family = FamilyMac
	}
	return sys
}

// findBrew finds Homebrew, which is missing from the PATH right after its
// install. One in /usr/local is an Intel Homebrew moved to this Mac with its
// owner's files: it installs nothing on Apple Silicon.
func findBrew() string {
	if path, err := lookPath("brew"); err == nil && path != "/usr/local/bin/brew" {
		return path
	}
	if fi, err := os.Stat(homebrewBin); err == nil && !fi.IsDir() {
		return homebrewBin
	}
	return ""
}

// applicationsDirs are where apps are installed; a seam for tests.
var applicationsDirs = func() []string {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return dirs
}

// findEngine finds the app that runs Docker's daemon; a zero App when
// there's none.
func findEngine(dirs []string) App {
	for _, app := range engineApps {
		for _, dir := range dirs {
			path := filepath.Join(dir, app.Path)
			if fi, err := os.Stat(path); err == nil && fi.IsDir() {
				return App{app.Name, path}
			}
		}
	}
	return App{}
}

// brewArgs are brew's arguments that install tool id.
func brewArgs(id string) ([]string, bool) {
	if id == IDDocker {
		return []string{"install", "--cask", dockerCask}, true
	}
	formula, ok := formulas[id]
	return []string{"install", formula}, ok
}

func macSummary(id string, sys System) (string, bool) {
	if Starts(id, sys) {
		return "Opens " + sys.Engine.Name, true
	}
	args, ok := brewArgs(id)
	if !ok {
		return "", false
	}
	command := "brew " + strings.Join(args, " ")
	what := "Runs " + command
	if sys.Brew == "" {
		what = "Installs Homebrew (brew.sh), then runs " + command
	}
	if id == IDDocker {
		what += " and opens Docker Desktop"
	}
	return what, true
}

// installMac installs d with Homebrew, or opens the Docker app that's
// already there. Homebrew runs as this user. It leaves a command for a
// terminal where something asks for a password: Homebrew's own install, and
// Docker's, which links its tools into /usr/local/bin.
func installMac(ctx context.Context, d Dependency, sys System, out io.Writer) (Result, error) {
	if Starts(d.ID, sys) {
		fmt.Fprintf(out, "Opening %s.\n", sys.Engine.Name)
		return Result{}, openApp(sys.Engine)
	}
	args, ok := brewArgs(d.ID)
	if !ok {
		return Result{}, fmt.Errorf("fleet can't install %s with Homebrew: see %s", d.Name, d.InstallURL)
	}
	if sys.Brew != "" && d.ID != IDDocker {
		fmt.Fprintf(out, "$ brew %s\n", strings.Join(args, " "))
		argv := append([]string{"/usr/bin/env"}, brewEnv...)
		if err := runStreaming(ctx, append(append(argv, sys.Brew), args...), out); err != nil {
			return Result{}, fmt.Errorf("the install failed: %w", err)
		}
		return Result{}, nil
	}
	dir, err := os.MkdirTemp("", "fleet-install-*")
	if err != nil {
		return Result{}, err
	}
	argv, err := brewScript(dir, d, sys.Brew, args)
	if err != nil {
		_ = os.RemoveAll(dir)
		return Result{}, err
	}
	fmt.Fprintln(out, "It goes on in the terminal, which asks for your password.")
	return Result{Terminal: &TerminalInstall{Argv: argv, Dir: dir}}, nil
}

// openGrace is how long openApp waits for open to fail; a seam for tests.
var openGrace = 3 * time.Second

// openApp opens app. open only returns once the app is up, and before an
// app's first run macOS has the user confirm it: there's no waiting for that.
func openApp(app App) error {
	cmd := exec.Command("open", app.Path)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		// It also fails while macOS still verifies the app it opened before.
		if err != nil && !appRunning(app) {
			return fmt.Errorf("%s didn't open: %w: %s", app.Name, err, firstLine(said.String()))
		}
	case <-time.After(openGrace):
	}
	return nil
}

// appRunning reports whether one of app's programs runs.
func appRunning(app App) bool {
	return exec.Command("pgrep", "-f", regexp.QuoteMeta(app.Path+"/Contents/")).Run() == nil
}

// brewScript writes the script that installs d with brew, and Homebrew first
// when brew is empty, and gives the command that runs it.
func brewScript(dir string, d Dependency, brew string, args []string) ([]string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "set -e\nexport %s\n", strings.Join(brewEnv, " "))
	intro := "fleet is installing " + d.Name + " with Homebrew."
	if brew == "" {
		brew = homebrewBin
		intro = "fleet is installing Homebrew (https://brew.sh), then " + d.Name + " with it."
		installer := shellquote.Single(filepath.Join(dir, "homebrew.sh"))
		fmt.Fprintf(&b, "curl -fsSL %s -o %s\n/bin/bash %s\necho\n", homebrewInstaller, installer, installer)
	}
	fmt.Fprintf(&b, "%s %s\n", shellquote.Single(brew), strings.Join(args, " "))
	if d.ID == IDDocker {
		// Not waiting for open: see openApp.
		fmt.Fprintf(&b, `for dir in %s; do
  if [ -d "$dir/Docker.app" ]; then
    nohup open "$dir/Docker.app" </dev/null >/dev/null 2>&1 &
    echo
    echo 'Docker Desktop is opening. Choose Open if macOS asks, then accept its terms.'
    break
  fi
done
`, quoteAll(applicationsDirs()))
	}
	installSh := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(installSh, []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	return terminalScript(dir, d.Name, intro, "/bin/sh "+shellquote.Single(installSh))
}
