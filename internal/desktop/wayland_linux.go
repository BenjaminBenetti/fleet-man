package desktop

import _ "embed"

// waylandScript runs inside the session's private D-Bus, with Xvnc already
// running on DISPLAY. GNOME can use that display directly if it supports
// X11. Other paths nest a Wayland compositor on the same private display.
//
//go:embed scripts/wayland.sh
var waylandScript string

//go:embed scripts/gnome49.js
var gnome49Viewer string

func waylandCommand(environment string) []string {
	argv := []string{"sh", "-c", waylandScript, "fleet-wayland", environment}
	if environment == "gnome" {
		argv = append(argv, gnome49Viewer)
	}
	return argv
}
