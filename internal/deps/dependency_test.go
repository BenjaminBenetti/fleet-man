package deps

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/platform"
)

// fakeBin puts executables named names on a PATH of their own.
func fakeBin(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func TestCheckListsRequiredToolsFirst(t *testing.T) {
	fakeBin(t)
	var ids []string
	required := map[string]bool{}
	for _, d := range Check() {
		ids = append(ids, d.ID)
		required[d.ID] = d.Required
		if d.Name == "" || d.Description == "" || d.Binary == "" {
			t.Errorf("%s lacks a name, description or binary: %+v", d.ID, d)
		}
		if d.Found {
			t.Errorf("%s found on an empty PATH", d.ID)
		}
	}
	if want := []string{IDDocker, IDDevcontainer, IDTmux, IDGH, IDCoder}; !slices.Equal(ids[:5], want) {
		t.Errorf("first ids %v, want %v", ids[:5], want)
	}
	for id, want := range map[string]bool{IDDocker: true, IDDevcontainer: true, IDTmux: true, IDGH: false, IDCoder: false} {
		if required[id] != want {
			t.Errorf("%s required = %v, want %v", id, required[id], want)
		}
	}
	if runtime.GOOS == "linux" && !slices.Contains(ids, IDXclip) && !slices.Contains(ids, IDWlClipboard) && !slices.Contains(ids, IDWindowsClipboard) {
		t.Errorf("no clipboard tool on Linux: %v", ids)
	}
}

func TestClipboardFollowsTheDisplay(t *testing.T) {
	if runtime.GOOS != "linux" || platform.IsWSL() {
		t.Skip("Linux's clipboard tools")
	}
	names := func(d platform.Display) (ids []string) {
		for _, c := range clipboardFor(d) {
			ids = append(ids, c.ID)
		}
		return ids
	}
	for d, want := range map[platform.Display][]string{
		platform.DisplayWayland: {IDWlClipboard},
		platform.DisplayX11:     {IDXclip},
		platform.DisplayUnknown: {IDWlClipboard, IDXclip},
	} {
		if got := names(d); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", d, got, want)
		}
	}
	for _, c := range clipboardFor(platform.DisplayUnknown) {
		if !c.TerminalUI {
			t.Errorf("%s isn't marked as the terminal UI's", c.ID)
		}
	}
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	for _, tool := range CheckTools() {
		if tool.ID == IDXclip {
			t.Error("Settings lists xclip in a Wayland session")
		}
	}
}

func TestCheckKeepsAToolThatDoesntWorkOffTheFoundList(t *testing.T) {
	fakeBin(t, "docker", "tmux")
	old := probe
	probe = func(id, _ string) string {
		if id == IDDocker {
			return "Installed, but its daemon isn't running."
		}
		return ""
	}
	t.Cleanup(func() { probe = old })
	for _, d := range Check() {
		switch d.ID {
		case IDDocker:
			if d.Found || d.Problem == "" {
				t.Errorf("docker with a problem: %+v", d)
			}
		case IDTmux:
			if !d.Found || d.Problem != "" {
				t.Errorf("tmux: %+v", d)
			}
		}
	}
}

func TestDockerProblemText(t *testing.T) {
	cases := []struct {
		name, out string
		timedOut  bool
		goos      string
		engine    string
		group     groupState
		want      string
	}{
		{"socket denied, joined later", "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock", false, "linux", "", groupNotInSession, "Log out and back in"},
		{"socket denied, not a member", "Got permission denied while trying to connect", false, "linux", "", groupNotMember, "join the docker group"},
		{"daemon down", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?", false, "linux", "", groupMember, "systemctl enable --now docker"},
		{"desktop socket denied", "permission denied while trying to connect to the Docker daemon socket", false, "darwin", "Docker Desktop", groupNotMember, "not working: permission denied"},
		{"desktop down", "Cannot connect to the Docker daemon at unix:///Users/me/.docker/run/docker.sock. Is the docker daemon running?", false, "darwin", "Docker Desktop", groupNotMember, "Docker Desktop isn't running"},
		{"another app down", "Cannot connect to the Docker daemon at unix:///Users/me/.orbstack/run/docker.sock.", false, "darwin", "OrbStack", groupNotMember, "OrbStack isn't running"},
		{"no app", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.", false, "darwin", "", groupNotMember, "no Docker daemon running"},
		{"hangs", "", true, "linux", "", groupMember, "doesn't answer"},
		{"else", "error during connect: something odd\nmore", false, "linux", "", groupMember, "not working: error during connect: something odd"},
	}
	for _, c := range cases {
		if got := dockerProblemText(c.out, c.timedOut, c.goos, c.engine, c.group); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want it to say %q", c.name, got, c.want)
		}
	}
}

func TestDevcontainerProblemRunsTheCLIOnceUntilItChanges(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "runs")
	cli := filepath.Join(dir, "devcontainer")
	write := func(script string) {
		if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("#!/bin/sh\necho run >> " + count + "\necho 'SyntaxError: Unexpected token' >&2\nexit 1\n")
	t.Setenv("PATH", dir)
	devcontainerCache.key = ""
	if got := devcontainerProblem(cli); !strings.Contains(got, "Unexpected token") || !strings.Contains(got, minNode) {
		t.Errorf("failing CLI: %q", got)
	}
	_ = devcontainerProblem(cli)
	if runs, _ := os.ReadFile(count); strings.Count(string(runs), "run") != 1 {
		t.Errorf("ran %d times for one unchanged CLI", strings.Count(string(runs), "run"))
	}
	write("#!/bin/sh\necho 0.92.0\n")
	if got := devcontainerProblem(cli); got != "" {
		t.Errorf("working CLI: %q", got)
	}
}

func TestDockerInstallsFromDesktopOnMacOS(t *testing.T) {
	if got := dockerInstallURL("darwin"); !strings.Contains(got, "desktop") {
		t.Errorf("macOS: %s", got)
	}
	if got := dockerInstallURL("linux"); !strings.Contains(got, "engine") {
		t.Errorf("Linux: %s", got)
	}
}
