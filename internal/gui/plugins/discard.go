package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
)

// A plugin installed from a registry and then changed by hand is not updated:
// its changes would be lost. Discarding them puts back just the version that
// was installed, of the commit its receipt names, from the registry's cache;
// the changed folder goes to the trash, and the plugin's data, which is not in
// its folder, stays. It installs nothing newer: that is an update, after.

// LocalChanges is a plugin whose folder is not as it was installed, and what
// discarding its changes would put back. Edits is a digest of the folder as it
// is, which the discard must find unchanged: what the user confirmed.
type LocalChanges struct {
	Plugin       string `json:"plugin"`
	RegistryName string `json:"registryName"`
	URL          string `json:"url"`
	Version      string `json:"version"`
	Commit       string `json:"commit"`
	Content      string `json:"content"`
	// Why is the first change found, as the Plugins page tells it.
	Why   string `json:"why"`
	Edits string `json:"edits"`
}

// Discard asks to discard a plugin's local changes, as they were confirmed.
type Discard struct {
	Plugin  string `json:"plugin"`
	Commit  string `json:"commit"`
	Content string `json:"content"`
	Edits   string `json:"edits"`
}

// Discarded is a plugin put back as it was installed; Trash has the folder
// with its changes.
type Discarded struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`
	Trash   string `json:"trash"`
}

// Changes is what discarding a plugin's local changes would do, or why it
// cannot: it is of a registry that is still the user's, which has its version
// in its cache, and its folder is one of plain files and folders that changed.
func (r *Registries) Changes(ctx context.Context, id string) (LocalChanges, error) {
	c, _, _, err := r.changes(ctx, id)
	return c, err
}

func (r *Registries) changes(ctx context.Context, id string) (LocalChanges, Receipt, *Entry, error) {
	if err := ValidID(id); err != nil {
		return LocalChanges{}, Receipt{}, nil, err
	}
	rec, ok := ReadReceipt(id)
	if !ok {
		return LocalChanges{}, Receipt{}, nil, &Conflict{Why: fmt.Sprintf("%s is not from a registry", id)}
	}
	reg, err := r.find(rec.Registry)
	if err != nil || !sameSource(rec, reg) {
		return LocalChanges{}, Receipt{}, nil, &Conflict{Why: removedSource(rec) + ": its installed version cannot be restored"}
	}
	state, why := localState(rec)
	switch state {
	case LocalClean:
		return LocalChanges{}, Receipt{}, nil, &Conflict{Why: fmt.Sprintf("%s has no local changes", id)}
	case LocalLink:
		return LocalChanges{}, Receipt{}, nil, &Conflict{Why: fmt.Sprintf("%s: its folder is a link, which Fleet does not replace", id)}
	case LocalMissing:
		return LocalChanges{}, Receipt{}, nil, &Conflict{Why: fmt.Sprintf("%s is gone", id)}
	}
	edits, err := folderDigest(filepath.Join(Dir(), id))
	if err != nil {
		return LocalChanges{}, Receipt{}, nil, fmt.Errorf("%s: %w", id, err)
	}
	e, err := r.installedEntry(ctx, reg, rec)
	if err != nil {
		return LocalChanges{}, Receipt{}, nil, err
	}
	c := LocalChanges{
		Plugin: id, RegistryName: rec.RegistryName, URL: rec.URL, Version: rec.Version,
		Commit: rec.Commit, Content: rec.Content, Why: why, Edits: edits,
	}
	return c, rec, e, nil
}

// installedEntry is the registry's plugin as rec installed it, from the cache:
// never fetched, so never another version.
func (r *Registries) installedEntry(ctx context.Context, reg Registry, rec Receipt) (*Entry, error) {
	gone := fmt.Errorf("%s %s (%s) is no longer in Fleet's copy of %s", rec.Plugin, rec.Version, shortCommit(rec.Commit), rec.RegistryName)
	cat, _, err := r.catalogAt(ctx, reg, rec.Commit)
	if err != nil {
		return nil, gone
	}
	e := cat.find(rec.Plugin)
	if e == nil || e.Content != rec.Content || e.Tree != rec.Tree {
		return nil, gone
	}
	return e, nil
}

// Discard puts a plugin back as it was installed, if its folder is as it was
// when the user confirmed it.
func (r *Registries) Discard(ctx context.Context, in Discard) (Discarded, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	cur, rec, e, err := r.changes(ctx, in.Plugin)
	if err != nil {
		return Discarded{}, err
	}
	id := in.Plugin
	if cur.Commit != in.Commit || cur.Content != in.Content || in.Edits == "" || cur.Edits != in.Edits {
		return Discarded{}, &Conflict{Why: fmt.Sprintf("%s changed since you confirmed: look again", id)}
	}
	reg, err := r.find(rec.Registry)
	if err != nil {
		return Discarded{}, err
	}
	g, err := r.repo(reg)
	if err != nil {
		return Discarded{}, err
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return Discarded{}, err
	}
	stage, err := os.MkdirTemp(Dir(), ".registry-")
	if err != nil {
		return Discarded{}, err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, id)
	sums, err := unpackEntry(ctx, g, e, staged)
	if err != nil {
		return Discarded{}, fmt.Errorf("%s: %w", id, err)
	}
	if !maps.Equal(sums, rec.Files) {
		return Discarded{}, fmt.Errorf("%s: what was restored is not what was installed", id)
	}
	// What the user confirmed may have changed meanwhile.
	still := func() error {
		now, ok := ReadReceipt(id)
		if !ok || now.Commit != rec.Commit || now.Content != rec.Content || !sameSource(now, reg) {
			return &Conflict{Why: fmt.Sprintf("%s changed since you confirmed: look again", id)}
		}
		edits, err := folderDigest(filepath.Join(Dir(), id))
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		if edits != in.Edits {
			return &Conflict{Why: fmt.Sprintf("%s changed since you confirmed: look again", id)}
		}
		return nil
	}
	trash, err := r.Manager.swap(id, staged, true, still, func(string) Receipt { return rec })
	if err != nil {
		return Discarded{}, err
	}
	if err := g.pin(ctx, installedRef(id), rec.Commit); err != nil {
		r.logf("gui: registry %s: %v", reg.ID, err)
	}
	r.Manager.Look()
	r.Publish()
	return Discarded{Plugin: id, Version: rec.Version, Trash: trash}, nil
}

// folderDigest is of a plugin's folder as it is: each name in it, its kind,
// and of a file its content and whether it runs. It follows no link, and
// gives up on a folder far larger than a plugin may be.
func folderDigest(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errors.New("its folder is a link or not a folder")
	}
	h := sha256.New()
	names := 0
	left := int64(2 * maxShared)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if names++; names > 2*maxSharedFiles {
			return errors.New("it has too many files to check")
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		switch t := d.Type(); {
		case t.IsDir():
			fmt.Fprintf(h, "d %q\n", rel)
		case t&fs.ModeSymlink != 0:
			to, err := os.Readlink(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "l %q %q\n", rel, to)
		case t.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			if left -= info.Size(); left < 0 {
				return errors.New("it is too large to check")
			}
			sum, err := sumOf(p, info)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "f %q %t %s\n", rel, info.Mode()&0o111 != 0, sum)
		default:
			fmt.Fprintf(h, "o %q %v\n", rel, t)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sumOf is the sha256 of the regular file at p that info describes; not of
// what a link put there since would lead to.
func sumOf(p string, info fs.FileInfo) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(now, info) {
		return "", fmt.Errorf("%s changed while it was read", filepath.Base(p))
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, info.Size()+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
