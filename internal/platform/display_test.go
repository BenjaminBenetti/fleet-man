package platform

import "testing"

func TestDisplayServer(t *testing.T) {
	cases := []struct {
		name, wayland, x, session string
		want                      Display
	}{
		{"wayland, with xwayland", "wayland-0", ":0", "wayland", DisplayWayland},
		{"x11", "", ":1", "x11", DisplayX11},
		{"x without a session type", "", ":1", "", DisplayX11},
		{"only the session type", "", "", "Wayland", DisplayWayland},
		{"tty", "", "", "tty", DisplayUnknown},
		{"nothing", "", "", "", DisplayUnknown},
	}
	for _, c := range cases {
		t.Setenv("WAYLAND_DISPLAY", c.wayland)
		t.Setenv("DISPLAY", c.x)
		t.Setenv("XDG_SESSION_TYPE", c.session)
		if got := DisplayServer(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
