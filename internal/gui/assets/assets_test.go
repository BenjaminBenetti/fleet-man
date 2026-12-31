//go:build !nok8s

package assets

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	files, _, err := inventory()
	if err != nil {
		t.Fatal(err)
	}
	target, err := Install(dir)
	if len(files) == 0 {
		if !errors.Is(err, ErrMissing) {
			t.Fatalf("an empty app: %v", err)
		}
		t.Skip("built without `make gui`")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(files, "main.cjs", "preload.cjs", "renderer/index.html", "renderer/popout.html",
		"third-party/noVNC/core/rfb.js", "third-party/noVNC/LICENSE.txt", "third-party/noVNC/docs/LICENSE.MPL-2.0",
		"third-party/noVNC/vendor/pako/LICENSE") {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Error(err)
		}
	}
	stale := filepath.Join(dir, "0123456789abcdef")
	if err := os.Mkdir(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	// A damaged install is replaced, and the apps of other builds go.
	if err := os.Remove(filepath.Join(target, ".complete")); err != nil {
		t.Fatal(err)
	}
	again, err := Install(dir)
	if err != nil || again != target {
		t.Fatalf("%s, %v; want %s", again, err, target)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", stale, err)
	}
}
