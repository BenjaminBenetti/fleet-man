// Package yapman locates the folders Yap Man shares with its thinking agent.
package yapman

import (
	"os"
	"path/filepath"
)

// Folders mirrors makeFolders in yap-man/cmd/yap-man/agent.go. The agent
// reads these at the start of computer control, even with a custom data home.
type Folders struct {
	Skills string
	MCP    string
}

// Detect is read-only. Either folder can already exist (Yap Man's settings
// can create them individually). Before the first run, look for the GNOME
// extension or Yap Man's private Pi agent directory. Never put a bearer
// token in an unrelated project just because it happens to be named ~/yap.
func Detect(home string) (Folders, bool) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	dirs := Folders{
		Skills: filepath.Join(home, "yap", "skills"),
		MCP:    filepath.Join(home, "yap", "mcp"),
	}
	for _, path := range []string{
		dirs.Skills, dirs.MCP,
		filepath.Join(data, "yap-man", "agent"),
		filepath.Join(data, "gnome-shell", "extensions", "yap-man@benjaminbenetti.github.com"),
	} {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return dirs, true
		}
	}
	return Folders{}, false
}
