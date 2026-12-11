package platform

import (
	"errors"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestLinuxTerminalOrderPutsTheDesktopsOwnFirst(t *testing.T) {
	first := func(desktop string) string { return linuxTerminalOrder(desktop)[0].bin }
	for desktop, want := range map[string]string{
		"XFCE":         "xfce4-terminal",
		"KDE":          "konsole",
		"ubuntu:GNOME": "ptyxis",
		"MATE":         "mate-terminal",
		"":             "ptyxis",
		"Hyprland":     "ptyxis",
	} {
		if got := first(desktop); got != want {
			t.Errorf("%q: first %s, want %s", desktop, got, want)
		}
	}
	if got := len(linuxTerminalOrder("XFCE")); got != len(linuxTerminals) {
		t.Errorf("reordering lost terminals: %d of %d", got, len(linuxTerminals))
	}
}

func TestTerminalCommandPassesTheCommandAsArguments(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux terminals")
	}
	argv := []string{"/bin/sh", "-c", "echo 'hi there'"}
	cases := map[string][]string{
		"xfce4-terminal": {"-x", "/bin/sh", "-c", "echo 'hi there'"},
		"gnome-terminal": {"--", "/bin/sh", "-c", "echo 'hi there'"},
		"konsole":        {"-e", "/bin/sh", "-c", "echo 'hi there'"},
		"kitty":          {"/bin/sh", "-c", "echo 'hi there'"},
		"wezterm":        {"start", "--", "/bin/sh", "-c", "echo 'hi there'"},
	}
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	t.Setenv("XDG_CURRENT_DESKTOP", "")
	for bin, want := range cases {
		lookPath = func(file string) (string, error) {
			if file == bin {
				return "/usr/bin/" + bin, nil
			}
			return "", exec.ErrNotFound
		}
		cmd, err := TerminalCommand(argv)
		if err != nil {
			t.Fatalf("%s: %v", bin, err)
		}
		if cmd.Path != "/usr/bin/"+bin || !slices.Equal(cmd.Args[1:], want) {
			t.Errorf("%s: %q %q, want %q", bin, cmd.Path, cmd.Args[1:], want)
		}
	}
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if _, err := TerminalCommand(argv); err == nil || !strings.Contains(err.Error(), "no terminal found") {
		t.Errorf("no terminal: %v", err)
	}
	if _, err := TerminalCommand(nil); err == nil {
		t.Error("an empty command")
	}
}

func TestMacTerminalScriptQuotesForShellAndAppleScript(t *testing.T) {
	args := macTerminalScript([]string{"/bin/sh", "-c", `echo "it's" \ok`})
	if len(args) != 8 || args[1] != `tell application "Terminal"` || args[7] != "end tell" {
		t.Fatalf("args %q", args)
	}
	// The shell sees: '/bin/sh' '-c' 'echo "it'\''s" \ok'; AppleScript
	// escapes its quotes and backslashes.
	want := `do script "'/bin/sh' '-c' 'echo \"it'\\''s\" \\ok'"`
	if args[5] != want {
		t.Errorf("do script:\n got %s\nwant %s", args[5], want)
	}
	if got := appleScriptString("a\nb"); got != `"a\nb"` {
		t.Errorf("newline: %s", got)
	}
}

func TestOpenTerminalReportsWhatTerminalCommandCant(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux terminals")
	}
	old := lookPath
	lookPath = func(string) (string, error) { return "", errors.New("none") }
	t.Cleanup(func() { lookPath = old })
	if err := OpenTerminal([]string{"true"}); err == nil {
		t.Error("opened a terminal with none installed")
	}
}
