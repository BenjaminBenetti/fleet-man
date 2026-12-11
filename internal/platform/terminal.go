package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// linuxTerminal is a terminal emulator and how it takes the command to run.
type linuxTerminal struct {
	bin  string
	args func(argv []string) []string
	// desktops are the XDG_CURRENT_DESKTOP names whose own terminal this is.
	desktops []string
}

func prefixed(flags ...string) func([]string) []string {
	return func(argv []string) []string { return append(slices.Clone(flags), argv...) }
}

// linuxTerminals are tried in order, each desktop's own first. Each takes
// the command as separate arguments: xfce4-terminal's -e and others take one
// string to split, so -x is used there.
var linuxTerminals = []linuxTerminal{
	{"ptyxis", prefixed("--"), []string{"GNOME"}},
	{"gnome-terminal", prefixed("--"), []string{"GNOME", "X-Cinnamon", "Unity"}},
	{"kgx", prefixed("--"), []string{"GNOME"}},
	{"konsole", prefixed("-e"), []string{"KDE"}},
	{"xfce4-terminal", prefixed("-x"), []string{"XFCE"}},
	{"mate-terminal", prefixed("-x"), []string{"MATE"}},
	{"alacritty", prefixed("-e"), nil},
	{"kitty", prefixed(), nil},
	{"wezterm", prefixed("start", "--"), nil},
	{"foot", prefixed(), nil},
	{"xterm", prefixed("-e"), nil},
}

// lookPath is exec.LookPath; a seam for tests.
var lookPath = exec.LookPath

// TerminalCommand returns the command that opens a new terminal window on
// the desktop running argv: Terminal on macOS, on Linux the desktop's own
// terminal, else the first one found.
func TerminalCommand(argv []string) (*exec.Cmd, error) {
	if len(argv) == 0 {
		return nil, errors.New("no command to run in a terminal")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("osascript", macTerminalScript(argv)...), nil
	case "linux":
		order := linuxTerminalOrder(os.Getenv("XDG_CURRENT_DESKTOP"))
		tried := make([]string, 0, len(order))
		for _, t := range order {
			if path, err := lookPath(t.bin); err == nil {
				return exec.Command(path, t.args(argv)...), nil
			}
			tried = append(tried, t.bin)
		}
		return nil, fmt.Errorf("no terminal found (tried: %s)", strings.Join(tried, ", "))
	}
	return nil, fmt.Errorf("fleet can't open a terminal on %s", runtime.GOOS)
}

// OpenTerminal opens a new terminal window running argv and returns once it
// started.
func OpenTerminal(argv []string) error {
	cmd, err := TerminalCommand(argv)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// linuxTerminalOrder puts the desktop's own terminals first.
func linuxTerminalOrder(desktop string) []linuxTerminal {
	names := strings.Split(desktop, ":")
	own := func(t linuxTerminal) bool {
		return slices.ContainsFunc(t.desktops, func(d string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, d) })
		})
	}
	var first, rest []linuxTerminal
	for _, t := range linuxTerminals {
		if own(t) {
			first = append(first, t)
		} else {
			rest = append(rest, t)
		}
	}
	return append(first, rest...)
}

// macTerminalScript is osascript's arguments: Terminal opens a window and
// runs argv, quoted for the shell, in it.
func macTerminalScript(argv []string) []string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shellquote.Single(a)
	}
	return []string{
		"-e", `tell application "Terminal"`,
		"-e", "activate",
		"-e", "do script " + appleScriptString(strings.Join(quoted, " ")),
		"-e", "end tell",
	}
}

// appleScriptString is s as an AppleScript string literal.
func appleScriptString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s) + `"`
}
