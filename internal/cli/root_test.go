package cli

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGUIIsDefault(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS does not require a display environment variable")
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("TMUX", "")
	t.Setenv("PATH", t.TempDir())

	for _, args := range [][]string{{}, {"gui"}} {
		out, err := runCLI(t, args...)
		if err == nil || !strings.Contains(err.Error(), "GUI") || !strings.Contains(err.Error(), "fleet tui") {
			t.Errorf("fleet %q without a display should report a GUI error and suggest fleet tui, got %q", args, out)
		}
	}
}

func TestTUIRequiresTmux(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("PATH", t.TempDir())
	out, err := runCLI(t, "tui")
	if err == nil || !strings.Contains(err.Error(), "tmux is required") {
		t.Fatalf("fleet tui without tmux: %q", out)
	}
}

func TestPasteClipboardCommandWSL(t *testing.T) {
	got := pasteClipboardCommandFor(true)
	if !strings.Contains(got, "powershell.exe") || !strings.Contains(got, "Get-Clipboard") {
		t.Fatalf("WSL paste command = %q, want PowerShell Get-Clipboard", got)
	}
}

func TestPasteClipboardCommandLinux(t *testing.T) {
	got := pasteClipboardCommandFor(false)
	for _, want := range []string{"wl-paste", "xsel", "xclip", "pbpaste"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Linux paste command = %q, want %q fallback", got, want)
		}
	}
}

// tmuxCommands splits a tmux ";"-chained argv into its commands.
func tmuxCommands(args []string) [][]string {
	var cmds [][]string
	cur := []string{}
	for _, a := range args[1:] {
		if a == ";" {
			cmds = append(cmds, cur)
			cur = []string{}
			continue
		}
		cur = append(cur, a)
	}
	return append(cmds, cur)
}

func TestTmuxSetupArgsHidesStatusForFleetSessionOnly(t *testing.T) {
	cmds := tmuxCommands(tmuxSetupArgs("fleet-abc123", "/bin/fleet", true))
	found := false
	for _, c := range cmds {
		got := strings.Join(c, " ")
		if got == "set -t fleet-abc123 status off" {
			found = true
		}
		// A global status change would hide the bar on every session of
		// a user's shared tmux server. tmux honours -g even beside -t.
		if (c[0] == "set" || c[0] == "set-option") && slices.Contains(c, "status") {
			for _, a := range c[1:] {
				if strings.HasPrefix(a, "-") && strings.Contains(a, "g") {
					t.Fatalf("status set globally: %q", got)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no session-scoped status off in %q", cmds)
	}
}

func TestTmuxSetupArgsTerminalFeaturesLast(t *testing.T) {
	for _, vimKeys := range []bool{true, false} {
		cmds := tmuxCommands(tmuxSetupArgs("fleet-abc123", "/bin/fleet", vimKeys))
		if last := strings.Join(cmds[len(cmds)-1], " "); !strings.HasPrefix(last, "set -as terminal-features") {
			t.Fatalf("vimKeys=%v: last command = %q, want terminal-features (fails on tmux <3.2)", vimKeys, last)
		}
	}
}

// TestTmuxSetupArgsQuotesTheBinary checks new-session's lone shell-command,
// which tmux hands to the user's default-shell, keeps a binary path with
// spaces in one word, and leaves a plain path bare: PowerShell, nushell and
// xonsh print a quoted command word instead of running it.
func TestTmuxSetupArgsQuotesTheBinary(t *testing.T) {
	for self, word := range map[string]string{
		"/Users/Jane Doe/bin/fleet": "'/Users/Jane Doe/bin/fleet'",
		"/usr/local/bin/fleet":      "/usr/local/bin/fleet",
	} {
		cmds := tmuxCommands(tmuxSetupArgs("fleet-abc123", self, false))
		want := []string{"new-session", "-d", "-s", "fleet-abc123", word + " tui"}
		if !slices.Equal(cmds[0], want) {
			t.Fatalf("first command = %q, want %q", cmds[0], want)
		}
	}
}
