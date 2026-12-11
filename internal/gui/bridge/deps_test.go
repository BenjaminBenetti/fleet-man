package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/deps"
)

func TestLineEmitterSendsWholeLines(t *testing.T) {
	var got []string
	w := &lineEmitter{emit: func(e installEvent) { got = append(got, e.Line) }}
	for _, chunk := range []string{"Reading pack", "age lists...\nDone\r\n\nSetting up tm", "ux  \n", "last"} {
		_, _ = io.WriteString(w, chunk)
	}
	w.flush()
	if want := []string{"Reading package lists...", "Done", "Setting up tmux", "last"}; !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// installFrames reads deps.install's events until it ends.
func installFrames(t *testing.T, c *client, id uint32) (events []installEvent, failure *WireError) {
	t.Helper()
	for {
		f := c.reply(id)
		if f.Event != nil {
			var e installEvent
			if err := json.Unmarshal(f.Event, &e); err != nil {
				t.Fatal(err)
			}
			events = append(events, e)
			continue
		}
		if f.Error != nil || f.End || f.Result != nil {
			return events, f.Error
		}
	}
}

func TestDepsInstallStreamsItsOutput(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)

	release := make(chan struct{})
	started := make(chan struct{})
	old := installDep
	installDep = func(_ context.Context, id string, out io.Writer) (deps.Result, error) {
		if id == "bad" {
			return deps.Result{}, errors.New("E: Unable to locate package")
		}
		close(started)
		<-release
		fmt.Fprintf(out, "$ install %s\nok\n", id)
		return deps.Result{Terminal: &deps.TerminalInstall{Argv: []string{"/bin/sh", "-c", "echo sudo asks"}, Dir: t.TempDir()}}, nil
	}
	t.Cleanup(func() { installDep = old })

	first := c.start("deps.install", map[string]string{"id": "tmux"})
	<-started
	// One at a time: a second waits for nothing, it fails.
	_, failure := installFrames(t, c, c.start("deps.install", map[string]string{"id": "gh"}))
	if failure == nil || !strings.Contains(failure.Message, "another install") {
		t.Errorf("a second install: %+v", failure)
	}
	close(release)
	events, failure := installFrames(t, c, first)
	if failure != nil {
		t.Fatalf("install failed: %+v", failure)
	}
	if want := []installEvent{{Line: "$ install tmux"}, {Line: "ok"}, {Terminal: true}}; !slices.Equal(events, want) {
		t.Errorf("events %+v, want %+v", events, want)
	}

	if _, failure := installFrames(t, c, c.start("deps.install", map[string]string{"id": "bad"})); failure == nil || !strings.Contains(failure.Message, "Unable to locate") {
		t.Errorf("a failing install: %+v", failure)
	}

	// The terminal's local command takes what the install left, once.
	if _, err := localCommands["deps-install"](b, context.Background(), "gh"); err == nil {
		t.Error("ran an install of gh that none left")
	}
	cmd, err := localCommands["deps-install"](b, context.Background(), "tmux")
	if err != nil || !slices.Equal(cmd.Args, []string{"/bin/sh", "-c", "echo sudo asks"}) {
		t.Fatalf("deps-install: %v %v", cmd, err)
	}
	if _, err := localCommands["deps-install"](b, context.Background(), "tmux"); err == nil {
		t.Error("ran the install twice")
	}
}

func TestALaterTerminalInstallDropsTheUnrunOne(t *testing.T) {
	b := &Bridge{}
	first := t.TempDir()
	b.leaveInstall("tmux", &deps.TerminalInstall{Argv: []string{"true"}, Dir: first})
	b.leaveInstall("gh", &deps.TerminalInstall{Argv: []string{"true"}, Dir: t.TempDir()})
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("kept the unrun install's files: %v", err)
	}
	if _, err := b.takeInstall("tmux"); err == nil {
		t.Error("ran the dropped install")
	}
	if _, err := b.takeInstall("gh"); err != nil {
		t.Error(err)
	}
}

func TestDepsAIOpensClaude(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	var asked string
	old := aiInstall
	aiInstall = func(id string) error { asked = id; return nil }
	t.Cleanup(func() { aiInstall = old })
	if _, failure := c.call("deps.ai", map[string]string{"id": "docker"}); failure != nil || asked != "docker" {
		t.Errorf("deps.ai: %+v, asked %q", failure, asked)
	}
}

func TestDepsCheckNamesEachTool(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	raw, failure := c.call("deps.check", nil)
	if failure != nil {
		t.Fatal(failure)
	}
	var list []depView
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	seen := map[string]depView{}
	for _, d := range list {
		if d.ID == deps.IDXclip || d.ID == deps.IDWlClipboard || d.ID == deps.IDWindowsClipboard {
			t.Errorf("the GUI lists %s, a tool of the terminal UI", d.ID)
		}
		if d.ID == "" {
			t.Errorf("%s has no id", d.Name)
		}
		seen[d.ID] = d
	}
	for _, id := range []string{deps.IDDocker, deps.IDDevcontainer, deps.IDTmux, deps.IDGH} {
		if _, ok := seen[id]; !ok {
			t.Errorf("no %s in %+v", id, list)
		}
	}
	if !seen[deps.IDDocker].Required || seen[deps.IDGH].Required {
		t.Errorf("docker required %v, gh required %v", seen[deps.IDDocker].Required, seen[deps.IDGH].Required)
	}
}
