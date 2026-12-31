package desktop

import "strings"

// Environment describes a choice in New session for one particular instance.
// A preinstalled desktop can work even where Fleet cannot install packages.
type Environment struct {
	ID, Name           string
	Installed          bool
	UnavailableReason  string
	MissingAccelerator bool
}

// A profile lists the executables one launch path needs, separated by spaces.
// A command can have alternative spellings, such as Xvnc and Xtigervnc. Keep
// detection and the installer's postcondition on the same list. Only these
// built-in specifications are ever used to construct a shell command.
type environmentSpec struct {
	id, name string
	profiles []string
}

const commonCommands = "Xtigervnc|Xvnc dbus-run-session xkbcomp xprop"
const nestedCommands = "Xwayland xdotool xwininfo xev awk"

type gnomeMode int

const (
	gnomeX11 gnomeMode = iota
	gnomeGJS
	gnomeDevkit
)

var catalog = []environmentSpec{
	{"xfce", "Xfce", []string{"startxfce4 xfwm4 xfce4-panel xfdesktop"}},
	{"kde", "KDE Plasma", []string{
		"startplasma-x11 kwin_x11 plasmashell",
		"kwin_wayland plasmashell gdbus " + nestedCommands,
	}},
	{"gnome", "GNOME", []string{"gnome-shell gdbus gsettings xterm"}},
	{"hyprland", "Hyprland", []string{"Hyprland hyprctl kwin_wayland foot wofi " + nestedCommands}},
	{"mate", "MATE", []string{"mate-session mate-panel marco"}},
	{"lxqt", "LXQt", []string{"startlxqt lxqt-panel openbox"}},
	{"cinnamon", "Cinnamon", []string{"cinnamon-session cinnamon"}},
}

func lookupEnvironment(id string) (environmentSpec, bool) {
	for _, e := range catalog {
		if e.id == id {
			return e, true
		}
	}
	return environmentSpec{}, false
}

// ValidEnvironment accepts only IDs that have a launch recipe.
func ValidEnvironment(id string) bool {
	_, ok := lookupEnvironment(id)
	return ok
}

// EnvironmentName is also used for existing sessions, which carry only an ID.
// Keep an ID from a newer daemon readable.
func EnvironmentName(id string) string {
	if e, ok := lookupEnvironment(id); ok {
		return e.name
	}
	return id
}

// commands returns alternative ways to satisfy all launch requirements.
func (e environmentSpec) commands(mode gnomeMode) []string {
	prefix := commonCommands + " "
	if e.id == "gnome" && mode != gnomeX11 {
		prefix += nestedCommands + " pipewire wireplumber "
		if mode == gnomeGJS {
			prefix += "gjs "
		} else {
			prefix += "mutter-devkit|/usr/libexec/mutter-devkit|/usr/lib/mutter-devkit "
		}
	}
	var commands []string
	for _, profile := range e.profiles {
		commands = append(commands, prefix+profile)
	}
	return commands
}

func hasCommands(have map[string]bool, commands string) bool {
	for _, word := range strings.Fields(commands) {
		found := false
		for cmd := range strings.SplitSeq(word, "|") {
			if have[cmd] {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
