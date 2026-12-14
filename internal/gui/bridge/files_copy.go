package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

// files.copy copies into an existing folder. An ordinary paste never replaces
// or merges with an existing item. Report each destination as it completes.
func (b *Bridge) copyFiles(c *Call, raw json.RawMessage) error {
	var p struct {
		fileTarget
		Op    string
		Dir   string
		Paths []string
	}
	if err := bind(raw, &p); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.ctx, copyTimeout)
	defer cancel()
	f, err := b.files(ctx, p.fileTarget)
	if err != nil {
		return err
	}
	var taken map[string]bool
	switch p.Op {
	case "download":
		if !filepath.IsAbs(p.Dir) {
			return errors.New("choose a destination folder")
		}
	case "upload", "copy":
		if !path.IsAbs(p.Dir) {
			return errors.New("choose a destination folder in the instance")
		}
		dir, err := f.list(ctx, p.Dir)
		if err != nil {
			return err
		}
		p.Dir = dir.Dir
		taken = make(map[string]bool, len(dir.Entries))
		for _, e := range dir.Entries {
			taken[e.Name] = true
		}
	default:
		return errors.New("unknown file operation")
	}
	for _, src := range p.Paths {
		name := path.Base(src)
		if !path.IsAbs(src) || !fileName(name) || path.Clean(src) != src {
			return fmt.Errorf("invalid source path %q", src)
		}
		dst := p.Dir
		if taken != nil {
			for i := 1; taken[name]; i++ {
				name = duplicateName(path.Base(src), i)
			}
			taken[name] = true
			dst = path.Join(p.Dir, name)
		}
		final, err := f.copy(ctx, p.Op, src, dst)
		if err != nil {
			return fmt.Errorf("copy %s: %w", path.Base(src), err)
		}
		if err := c.Emit(final); err != nil {
			return err
		}
	}
	return nil
}

func (f fileBrowser) copy(ctx context.Context, op, src, dst string) (string, error) {
	if op == "copy" {
		// In-instance drags and pastes stay in the instance. cp also
		// catches recursive copies through symlinks and mount aliases.
		if strings.HasPrefix(dst, src+"/") {
			return "", errors.New("a folder cannot be copied into itself")
		}
		_, err := f.run(ctx, 0, "cp", "-Rn", "--", src, dst)
		return dst, err
	}
	remote := func(name string) fleetclient.ResolvedEndpoint {
		return fleetclient.ResolvedEndpoint{Fleet: f.Fleet, Instance: f.Instance, Path: name}
	}
	from, to := remote(src), remote(dst)
	if op == "download" {
		to = fleetclient.ResolvedEndpoint{Local: true, Path: dst}
	} else {
		from = fleetclient.ResolvedEndpoint{Local: true, Path: src}
	}
	res, err := fleetclient.Copy(ctx, f.svc, from, to, browserPolicy{path.Base(src)})
	return res.DestPath, err
}

func duplicateName(name string, n int) string {
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	if n == 1 {
		return stem + " copy" + ext
	}
	return fmt.Sprintf("%s copy %d%s", stem, n, ext)
}

// Use the selected name for a download, never a path suggested by the
// daemon. Lstat counts even a dangling symlink as an occupied name.
type browserPolicy struct{ name string }

func (browserPolicy) ResolveSrc(src string) string { return src }

func (p browserPolicy) ResolveDest(dir, _ string) (string, error) {
	if !fileName(p.name) || !filepath.IsLocal(p.name) || filepath.Base(p.name) != p.name {
		return "", errors.New("invalid file name")
	}
	name := p.name
	for i := 1; ; i++ {
		dst := filepath.Join(dir, name)
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			return dst, nil
		} else if err != nil {
			return "", err
		}
		name = duplicateName(p.name, i)
	}
}
