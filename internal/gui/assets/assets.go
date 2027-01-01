//go:build !nok8s

// Package assets holds the GUI's Electron app (main, preload and renderer),
// built from gui/ by `make gui`. A fleet built without it has an empty one.
package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

//go:embed all:dist
var dist embed.FS

// ErrMissing reports a fleet built without `make gui`.
var ErrMissing = errors.New("this fleet was built without the GUI. Run `make gui` and build it again, or point FLEET_GUI_APP at gui/dist. Use `fleet tui` for the terminal UI")

// Install writes the app under dir, in a folder named after its content, and
// returns that folder. A complete install is left as it is.
func Install(dir string) (string, error) {
	files, sum, err := inventory()
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", ErrMissing
	}
	target := filepath.Join(dir, sum)
	if _, err := os.Stat(filepath.Join(target, ".complete")); err == nil {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for _, name := range files {
		body, err := dist.ReadFile("dist/" + name)
		if err != nil {
			return "", err
		}
		path := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, ".complete"), nil, 0o644); err != nil {
		return "", err
	}
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("install the GUI: %w", err)
	}
	prune(dir, sum)
	return target, nil
}

// inventory lists the app's files and a digest of them all.
func inventory() ([]string, string, error) {
	var files []string
	err := fs.WalkDir(dist, "dist", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".gitkeep" {
			return err
		}
		files = append(files, path[len("dist/"):])
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, name := range files {
		body, err := dist.ReadFile("dist/" + name)
		if err != nil {
			return nil, "", err
		}
		fmt.Fprintf(h, "%s %d\n", name, len(body))
		h.Write(body)
	}
	return files, hex.EncodeToString(h.Sum(nil))[:16], nil
}

// prune drops the apps of earlier builds.
func prune(dir, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != keep {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
