package deps

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/platform"
)

// aiTask is what a coding agent is told about installing one tool: what
// fleet needs of it, and the command that shows it works.
type aiTask struct{ needs, check string }

var aiTasks = map[string]aiTask{
	IDDocker: {
		"the docker CLI on the PATH and a running Docker daemon that this user can reach without sudo. On Linux, add me to the docker group and tell me whether I need to log out and back in for it to apply. On macOS, Docker Desktop (or another engine, such as Colima or OrbStack) has to be running.",
		"docker info",
	},
	IDDevcontainer: {
		fmt.Sprintf("the devcontainer CLI (the npm package %s) on the PATH. It needs Node.js %s or newer: if this machine's Node is older, or there's none, install a newer one in the way that suits this machine.", devcontainerPackage, minNode),
		"devcontainer --version",
	},
	IDTmux:        {"tmux on the PATH.", "tmux -V"},
	IDGH:          {"the GitHub CLI (gh) on the PATH. Once it's installed, offer to sign me in with `gh auth login`.", "gh --version"},
	IDCoder:       {"the Coder CLI (coder) on the PATH.", "coder version"},
	IDWlClipboard: {"wl-clipboard (wl-copy and wl-paste) on the PATH.", "wl-copy --version"},
	IDXclip:       {"xclip on the PATH.", "xclip -version"},
}

// CanAIInstall reports whether AIInstall has a task for tool id.
func CanAIInstall(id string) bool {
	_, ok := aiTasks[id]
	return ok
}

// openTerminal is platform.OpenTerminal; a seam for tests.
var openTerminal = platform.OpenTerminal

// ClaudePath finds Claude Code: on the PATH, or where its installer puts it.
func ClaudePath() (string, bool) {
	if path, err := exec.LookPath("claude"); err == nil {
		return path, true
	}
	// A window started outside a shell can have a PATH without them.
	places := []string{"/opt/homebrew/bin/claude", "/usr/local/bin/claude"}
	if home, err := os.UserHomeDir(); err == nil {
		places = append([]string{filepath.Join(home, ".local", "bin", "claude"), filepath.Join(home, ".claude", "local", "claude")}, places...)
	}
	for _, path := range places {
		if fi, err := os.Stat(path); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return path, true
		}
	}
	return "", false
}

// AIPrompt asks a coding agent to install d on this machine.
func AIPrompt(d Dependency, machine string) string {
	task := aiTasks[d.ID]
	return fmt.Sprintf(`Install %s on this computer for fleet (https://github.com/BenjaminBenetti/fleet-man), which runs coding agents in dev containers. %s

This computer: %s.

Fleet needs %s

Check what's already installed before changing anything, and prefer this system's own package manager. Before each command that needs sudo, tell me what it does. The install docs are at %s. When you're done, run `+"`%s`"+` to show it works.`,
		d.Name, d.Description, machine, task.needs, d.InstallURL, task.check)
}

// Machine describes this computer for a prompt: its OS and version, the
// CPU, and how it installs software.
func Machine(sys System) string {
	switch runtime.GOOS {
	case "darwin":
		desc := "macOS"
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output(); err == nil {
			desc += " " + strings.TrimSpace(string(out))
		}
		desc += " on " + runtime.GOARCH
		if _, err := exec.LookPath("brew"); err == nil {
			return desc + ", with Homebrew"
		}
		return desc + ", without Homebrew"
	case "linux":
		desc := sys.Name
		if desc == "" {
			desc = "Linux"
		}
		if platform.IsWSL() {
			desc += " in WSL"
		}
		desc += " on " + runtime.GOARCH
		if pm, ok := packageManager[sys.Family]; ok {
			return desc + ", which installs packages with " + pm
		}
		return desc
	}
	return runtime.GOOS + " on " + runtime.GOARCH
}

// AIInstall opens a terminal window in which Claude Code installs tool id.
func AIInstall(id string) error {
	d, ok := lookup(id)
	if !ok || !CanAIInstall(id) {
		return fmt.Errorf("fleet doesn't know how to ask for %q", id)
	}
	claude, ok := ClaudePath()
	if !ok {
		return fmt.Errorf("Claude Code isn't installed: see https://claude.com/claude-code")
	}
	// The prompt goes by file: a terminal's command line (and AppleScript's,
	// on macOS) is no place for a paragraph. The shell removes it once read.
	f, err := os.CreateTemp("", "fleet-ai-install-*.txt")
	if err != nil {
		return err
	}
	_, err = f.WriteString(AIPrompt(d, Machine(DetectSystem())))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	const run = `prompt=$(cat "$1"); rm -f "$1"; cd "$HOME" && exec "$0" "$prompt"`
	if err := openTerminal([]string{"/bin/sh", "-c", run, claude, f.Name()}); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}
