package platform

import (
	"os"
	"strings"
)

// Display is the display server of the session fleet runs in.
type Display string

const (
	DisplayWayland Display = "wayland"
	DisplayX11     Display = "x11"
	// DisplayUnknown: no sign of either.
	DisplayUnknown Display = ""
)

// DisplayServer says which display server this session uses, as its
// clipboard tools see it: a Wayland socket first, since a Wayland session
// also runs X programs through Xwayland, then an X display, then what the
// login manager recorded.
func DisplayServer() Display {
	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "":
		return DisplayWayland
	case os.Getenv("DISPLAY") != "":
		return DisplayX11
	}
	switch strings.ToLower(os.Getenv("XDG_SESSION_TYPE")) {
	case "wayland":
		return DisplayWayland
	case "x11":
		return DisplayX11
	}
	return DisplayUnknown
}
