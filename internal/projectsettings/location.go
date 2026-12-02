package projectsettings

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/safefs"
)

func ownedDir(info fs.FileInfo) bool {
	return info != nil && info.IsDir() && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func within(path, parent string) bool {
	return path == parent || strings.HasPrefix(path, parent+"/")
}

type mountPoints map[string]bool

func readMountPoints() (mountPoints, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := ReadBounded(f, 4<<20)
	if err != nil {
		return nil, err
	}
	points := mountPoints{}
	unescape := strings.NewReplacer(`\134`, `\`, `\040`, " ", `\011`, "\t", `\012`, "\n")
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			return nil, ErrPath
		}
		points[unescape.Replace(fields[4])] = true
	}
	return points, nil
}

// Check the paths the helper actually uses. The checkout itself can be a
// workspace mount. Its Git metadata, declarations and managed entries must
// belong to that checkout, including when the exec starts below its root.
func (m mountPoints) safe(root, launch string) bool {
	for point := range m {
		if within(point, filepath.Join(root, ".git")) {
			return false
		}
	}
	for dir := launch; ; dir = filepath.Dir(dir) {
		if m[filepath.Join(dir, ".mcp.json")] {
			return false
		}
		if dir == root || dir == launch {
			if m[filepath.Join(dir, ".claude")] || m[filepath.Join(dir, leaf)] || m[filepath.Join(dir, ".claude/.fleet-settings-swap")] {
				return false
			}
		}
		if dir == root {
			return true
		}
		if m[dir] || dir == "/" {
			return false
		}
	}
}

// Discover the nearest ordinary .git directory without asking Git to open a
// gitfile or follow an untrusted .git link. Keep the no-follow root handle for
// subsequent reads and writes. Unsupported client fallbacks stay unmanaged.
func checkoutRoot(launch string, mounts mountPoints) (*safefs.Root, error) {
	for _, key := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_SHALLOW_FILE"} {
		if os.Getenv(key) != "" {
			return nil, ErrScope
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || !filepath.IsAbs(launch) || filepath.Clean(launch) != launch {
		return nil, ErrScope
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, ErrScope
	}
	parts := strings.Split(launch, "/")
	if within(launch, "/fleet-mounts") || slices.Contains(parts, ".git") || slices.Contains(parts, ".claude") {
		return nil, ErrScope
	}
	system, err := safefs.Open("/", safefs.Options{})
	if err != nil {
		return nil, ErrScope
	}
	defer system.Close()
	homeInfo, err := os.Stat(home)
	if err != nil {
		return nil, ErrScope
	}
	for dir := launch; dir != "/" && !within(home, dir); dir = filepath.Dir(dir) {
		root, err := system.OpenRoot(strings.TrimPrefix(dir, "/"))
		if err != nil {
			return nil, ErrScope
		}
		info, err := root.Lstat(".")
		if err != nil || !ownedDir(info) || os.SameFile(info, homeInfo) {
			root.Close()
			return nil, ErrScope
		}
		metadata, err := root.Lstat(".git")
		if errors.Is(err, fs.ErrNotExist) && !mounts[dir] {
			root.Close()
			continue
		}
		if err != nil || !ownedDir(metadata) || !mounts.safe(dir, launch) {
			root.Close()
			return nil, ErrScope
		}
		// An external common directory redirects Git outside this tree.
		// Recheck shallow state even when HEAD matches a cached receipt.
		for _, path := range []string{".git/commondir", ".git/shallow"} {
			if _, err := root.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				root.Close()
				return nil, ErrScope
			}
		}
		return root, nil
	}
	return nil, ErrScope
}
