package desktop

import _ "embed"

// waylandScript runs inside the session's private D-Bus, with Xvnc already
// running on DISPLAY. Nesting the compositor there keeps both the viewer
// transport and the permission boundary identical to the X11 sessions.
//
//go:embed scripts/wayland.sh
var waylandScript string

func waylandCommand(environment string) []string {
	return []string{"sh", "-c", waylandScript, "fleet-wayland", environment}
}
