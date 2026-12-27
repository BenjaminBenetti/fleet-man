package yapman

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDetect(t *testing.T) {
	for _, tt := range []struct {
		name, marker, data string
		want               bool
	}{
		{"absent", "", "", false},
		{"unrelated project", "yap", "", false},
		{"skills opened in settings", "yap/skills", "", true},
		{"MCP opened in settings", "yap/mcp", "", true},
		{"agent", ".local/share/yap-man/agent", "", true},
		{"GNOME extension", ".local/share/gnome-shell/extensions/yap-man@benjaminbenetti.github.com", "", true},
		{"custom data home", "data/yap-man/agent", "/data", true},
		{"data home moved", ".local/share/yap-man/agent", "/data", false},
		{"relative data home ignored", ".local/share/yap-man/agent", "relative", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			data := tt.data
			if data == "/data" {
				data = filepath.Join(home, "data")
			}
			t.Setenv("XDG_DATA_HOME", data)
			if err := os.MkdirAll(filepath.Join(home, tt.marker), 0o750); err != nil {
				t.Fatal(err)
			}
			dirs, ok := Detect(home)
			want := Folders{filepath.Join(home, "yap", "skills"), filepath.Join(home, "yap", "mcp")}
			if ok != tt.want || ok && dirs != want {
				t.Fatalf("Detect() = %+v, %t, want detected = %t", dirs, ok, tt.want)
			}
			if tt.marker == "" {
				if _, err := os.Stat(filepath.Join(home, "yap")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("detection created ~/yap")
				}
			}
		})
	}
}
