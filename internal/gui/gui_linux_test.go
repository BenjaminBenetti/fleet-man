//go:build !nok8s

package gui

import (
	"net"
	"path/filepath"
	"testing"
)

func TestNeedsWaylandFlag(t *testing.T) {
	dir := t.TempDir()
	const name = "wayland-1"
	socket := filepath.Join(dir, name)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	t.Setenv("DISPLAY", ":0")
	for _, c := range []struct {
		session, display, runtimeDir string
		want                         bool
	}{
		{"", name, dir, true},
		{"tty", socket, "", true},
		{"x11", name, dir, false},
		{"wayland", name, dir, false},
		{"", "", dir, false},
		{"", name, "", false},
		{"", "missing", dir, false},
		{"", dir, dir, false},
	} {
		t.Setenv("XDG_SESSION_TYPE", c.session)
		t.Setenv("WAYLAND_DISPLAY", c.display)
		t.Setenv("XDG_RUNTIME_DIR", c.runtimeDir)
		if got := needsWaylandFlag(); got != c.want {
			t.Errorf("session %q, display %q, runtime directory %q: got %v, want %v", c.session, c.display, c.runtimeDir, got, c.want)
		}
	}
}
