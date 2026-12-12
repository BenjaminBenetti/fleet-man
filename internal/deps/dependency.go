package deps

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/platform"
)

// Dependency IDs: stable keys the GUI installs by.
const (
	IDDocker           = "docker"
	IDDevcontainer     = "devcontainer"
	IDTmux             = "tmux"
	IDGH               = "gh"
	IDCoder            = "coder"
	IDWlClipboard      = "wl-clipboard"
	IDXclip            = "xclip"
	IDWindowsClipboard = "windows-clipboard"
)

// Dependency describes a binary dependency and how to install it.
type Dependency struct {
	ID          string
	Name        string
	Binary      string
	Required    bool
	InstallURL  string
	Description string
	// Found is true when the binary is on the PATH and, for docker and the
	// devcontainer CLI, also works for this user.
	Found bool
	// Problem says why a binary that is on the PATH doesn't work yet.
	Problem string
	// TerminalUI: only the terminal UI uses it (the clipboard tools), so the
	// desktop GUI doesn't list it.
	TerminalUI bool
}

// Check reports, for each tool fleet uses on this machine, whether it is
// there and works. Required ones come first.
func Check() []Dependency {
	deps := append(definitions(), clipboardDeps()...)
	for i := range deps {
		path, err := exec.LookPath(deps[i].Binary)
		if err != nil {
			continue
		}
		deps[i].Problem = probe(deps[i].ID, path)
		deps[i].Found = deps[i].Problem == ""
	}
	return deps
}

// definitions are the tools every platform has a use for.
func definitions() []Dependency {
	return []Dependency{
		{
			ID:          IDDocker,
			Name:        "docker",
			Binary:      "docker",
			Required:    true,
			InstallURL:  dockerInstallURL(runtime.GOOS),
			Description: "Runs the containers fleet's instances live in.",
		},
		{
			ID:          IDDevcontainer,
			Name:        "devcontainer CLI",
			Binary:      "devcontainer",
			Required:    true,
			InstallURL:  "https://github.com/devcontainers/cli#npm-install",
			Description: "Builds and starts those containers from each repository's devcontainer.json.",
		},
		{
			ID:          IDTmux,
			Name:        "tmux",
			Binary:      "tmux",
			Required:    true,
			InstallURL:  "https://github.com/tmux/tmux/wiki/Installing",
			Description: "Terminal multiplexer — fleet runs its TUI inside a tmux session.",
		},
		{
			ID:          IDGH,
			Name:        "gh",
			Binary:      "gh",
			InstallURL:  "https://cli.github.com",
			Description: "GitHub CLI — pull request status on instances, and GitHub Codespaces.",
		},
		{
			ID:          IDCoder,
			Name:        "Coder CLI",
			Binary:      "coder",
			InstallURL:  "https://coder.com/docs/install",
			Description: "Runs instances in Coder workspaces.",
		},
	}
}

// clipboardDeps are the copy/paste tools of the terminal UI: Windows' own
// inside WSL, wl-clipboard or xclip on other Linux. macOS has pbcopy.
func clipboardDeps() []Dependency { return clipboardFor(platform.DisplayServer()) }

// clipboardFor is clipboardDeps in a session of display: on Linux, the tool
// the terminal UI uses there (tui/clipboard.go); both when there's no telling.
func clipboardFor(display platform.Display) []Dependency {
	switch {
	case platform.IsWSL():
		return []Dependency{{
			ID:          IDWindowsClipboard,
			Name:        "Windows clipboard",
			TerminalUI:  true,
			Binary:      "powershell.exe",
			Description: "Copy/paste support through the Windows clipboard when running inside WSL.",
		}}
	case runtime.GOOS == "linux":
		wl := Dependency{
			ID:          IDWlClipboard,
			Name:        "wl-clipboard",
			TerminalUI:  true,
			Binary:      "wl-copy",
			InstallURL:  wlClipboardInstallURL(),
			Description: "Copy/paste support on Wayland.",
		}
		x := Dependency{
			ID:          IDXclip,
			Name:        "xclip",
			TerminalUI:  true,
			Binary:      "xclip",
			InstallURL:  "https://github.com/astrand/xclip",
			Description: "Copy/paste support on X11.",
		}
		switch display {
		case platform.DisplayWayland:
			return []Dependency{wl}
		case platform.DisplayX11:
			return []Dependency{x}
		}
		return []Dependency{wl, x}
	}
	return nil
}

// probe says why the tool at path doesn't work; "" when it does or when
// nothing more than being on the PATH is asked of it. A seam for tests.
var probe = func(id, path string) string {
	switch id {
	case IDDocker:
		return dockerProblem(path)
	case IDDevcontainer:
		return devcontainerProblem(path)
	}
	return ""
}

// HasMissing returns true if any dependency in the list was not found.
func HasMissing(deps []Dependency) bool {
	for _, dep := range deps {
		if !dep.Found {
			return true
		}
	}
	return false
}

// ---- docker --------------------------------------------------------------------

// dockerProblem asks the daemon for its version: what fleet does first.
func dockerProblem(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err == nil {
		return ""
	}
	engine := ""
	if runtime.GOOS == "darwin" {
		engine = findEngine(applicationsDirs()).Name
	}
	return dockerProblemText(string(out), ctx.Err() != nil, runtime.GOOS, engine, dockerGroup())
}

// groupState is where this user stands with the docker group.
type groupState int

const (
	groupNotMember    groupState = iota
	groupMember                  // and this session has it
	groupNotInSession            // joined after this session began
)

// dockerGroup compares the group database with this process's groups: a
// user added to docker has it only in sessions begun after.
func dockerGroup() groupState {
	g, err := user.LookupGroup("docker")
	if err != nil {
		return groupNotMember
	}
	u, err := user.Current()
	if err != nil {
		return groupNotMember
	}
	ids, err := u.GroupIds()
	if err != nil || !slices.Contains(ids, g.Gid) {
		return groupNotMember
	}
	gid, _ := strconv.Atoi(g.Gid)
	if have, err := os.Getgroups(); err == nil && slices.Contains(have, gid) {
		return groupMember
	}
	return groupNotInSession
}

// dockerInstallURL is where Docker installs from: Docker Desktop on macOS,
// the engine elsewhere.
func dockerInstallURL(goos string) string {
	if goos == "darwin" {
		return "https://docs.docker.com/desktop/setup/install/mac-install/"
	}
	return "https://docs.docker.com/engine/install/"
}

// dockerProblemText reads what docker printed when its daemon gave no version.
// engine names the app that runs the daemon on macOS, if one is there.
func dockerProblemText(out string, timedOut bool, goos, engine string, group groupState) string {
	lower := strings.ToLower(out)
	switch {
	case timedOut:
		return "Installed, but its daemon doesn't answer."
	case strings.Contains(lower, "permission denied") && goos != "darwin":
		if group == groupNotInSession {
			return "Installed. Log out and back in so your new docker group membership applies."
		}
		return "Installed, but you may not use it: join the docker group (sudo usermod -aG docker $USER), then log out and back in."
	case strings.Contains(lower, "cannot connect to the docker daemon"), strings.Contains(lower, "is the docker daemon running"),
		strings.Contains(lower, "connection refused"), strings.Contains(lower, "no such file or directory"):
		if goos == "darwin" {
			if engine == "" {
				return "Installed, but there's no Docker daemon running, such as Docker Desktop's or Colima's."
			}
			return "Installed, but " + engine + " isn't running yet."
		}
		return "Installed, but its daemon isn't running: sudo systemctl enable --now docker"
	}
	if line := firstLine(out); line != "" {
		return "Installed, but not working: " + line
	}
	return "Installed, but not working."
}

// ---- devcontainer CLI ----------------------------------------------------------

// devcontainerCache remembers the last answer while neither the CLI nor
// node changed: running it takes a Node start, and the welcome dialog asks
// every few seconds.
var devcontainerCache struct {
	sync.Mutex
	key, problem string
}

// devcontainerProblem runs `devcontainer --version`: the CLI is a Node
// program, and an older Node than it needs breaks it.
func devcontainerProblem(path string) string {
	key := stamp(path)
	if node, err := exec.LookPath("node"); err == nil {
		key += "|" + stamp(node)
	}
	devcontainerCache.Lock()
	defer devcontainerCache.Unlock()
	if key == devcontainerCache.key {
		return devcontainerCache.problem
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	problem := ""
	if out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput(); err != nil {
		problem = fmt.Sprintf("Installed, but it doesn't run (it needs Node.js %s or newer): %s", minNode, lastLine(string(out)))
		if ctx.Err() != nil {
			problem = "Installed, but `devcontainer --version` didn't finish."
		}
	}
	devcontainerCache.key, devcontainerCache.problem = key, problem
	return problem
}

// stamp names a file's version: its path, size and modification time.
func stamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s:%d:%d", path, fi.Size(), fi.ModTime().UnixNano())
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
