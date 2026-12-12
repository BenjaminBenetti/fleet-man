package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// AddToolDirs appends to this process's PATH the folders where macOS keeps
// the tools fleet runs: a shell begun before Homebrew or a Docker app was
// installed lacks them, and so does fleet started from it. Coming last, they
// change nothing the PATH already finds. Elsewhere it does nothing.
func AddToolDirs() {
	if runtime.GOOS != "darwin" {
		return
	}
	home, _ := os.UserHomeDir()
	_ = os.Setenv("PATH", withDirs(os.Getenv("PATH"), macToolDirs(home)))
}

// macToolDirs are Homebrew's, the one Docker's apps link into, and the ones
// they use instead when they may not.
func macToolDirs(home string) []string {
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home != "" {
		for _, dir := range []string{".docker", ".orbstack", ".rd"} {
			dirs = append(dirs, filepath.Join(home, dir, "bin"))
		}
	}
	return dirs
}

// withDirs appends the dirs that path lacks.
func withDirs(path string, dirs []string) string {
	have := filepath.SplitList(path)
	for _, dir := range dirs {
		if !slices.Contains(have, dir) {
			have = append(have, dir)
		}
	}
	return strings.Join(have, string(os.PathListSeparator))
}
