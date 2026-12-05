package plugins

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// A plugin installed from a registry and then changed by hand is not updated:
// its changes would be lost. Discarding them puts back just the version that
// was installed, of the commit its receipt names, from the registry's cache;
// the changed folder goes to the trash, and the plugin's data, which is not in
// its folder, stays. It installs nothing newer: that is an update, after.
//
// The user confirms what Changes found, and Discard does just that or
// nothing: the same receipt, byte for byte (its source and this install of
// it), the very folder (os.SameFile), and what is in it. Changes keeps these
// under a token, which a discard takes once; a folder with a link or a special
// file in it is never discarded.

// LocalChanges is a plugin whose folder is not as it was installed, and what
// discarding its changes would put back. Token names this, for Discard.
type LocalChanges struct {
	Plugin       string `json:"plugin"`
	RegistryName string `json:"registryName"`
	URL          string `json:"url"`
	Version      string `json:"version"`
	Commit       string `json:"commit"`
	Content      string `json:"content"`
	// Why is the first change found, as the Plugins page tells it.
	Why   string `json:"why"`
	Token string `json:"token"`
}

// Discard asks to discard a plugin's local changes, as Changes told of them.
type Discard struct {
	Plugin string `json:"plugin"`
	Token  string `json:"token"`
}

// Discarded is a plugin put back as it was installed; Trash has the folder
// with its changes.
type Discarded struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`
	Trash   string `json:"trash"`
}

// confirmation is what a user was asked to confirm the discard of.
type confirmation struct {
	plugin  string
	receipt string
	dir     fs.FileInfo
	edits   string
	at      time.Time
}

// confirmFor is how long a confirmation may take; confirmsKept, how many are
// kept at once.
const (
	confirmFor   = 15 * time.Minute
	confirmsKept = 32
)

func (r *Registries) remember(c confirmation) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.confirms == nil {
		r.confirms = map[string]confirmation{}
	}
	oldest := ""
	for k, v := range r.confirms {
		if time.Since(v.at) > confirmFor {
			delete(r.confirms, k)
		} else if oldest == "" || v.at.Before(r.confirms[oldest].at) {
			oldest = k
		}
	}
	if len(r.confirms) >= confirmsKept {
		delete(r.confirms, oldest)
	}
	r.confirms[token] = c
	return token, nil
}

// take is the confirmation of token, once.
func (r *Registries) take(token string) (confirmation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.confirms[token]
	delete(r.confirms, token)
	return c, ok && time.Since(c.at) <= confirmFor
}

// Changes is what discarding a plugin's local changes would do, or why it
// cannot: it is of a registry that is still the user's, which has its version
// in its cache, and its folder is one of plain files and folders that changed.
func (r *Registries) Changes(ctx context.Context, id string) (_ LocalChanges, err error) {
	if err := ValidID(id); err != nil {
		return LocalChanges{}, err
	}
	// What a refusal found, the window shows: a row may offer this for a
	// change since undone, of a file the window is not told of.
	defer func() {
		var c *Conflict
		if errors.As(err, &c) {
			r.Publish()
		}
	}()
	rec, sum, ok := readReceipt(id)
	if !ok {
		return LocalChanges{}, &Conflict{Why: fmt.Sprintf("%s is not from a registry", id)}
	}
	reg, err := r.find(rec.Registry)
	if err != nil || !sameSource(rec, reg) {
		return LocalChanges{}, &Conflict{Why: removedSource(rec) + ": its installed version cannot be restored"}
	}
	state, why := r.localState(ctx, rec)
	switch state {
	case LocalClean:
		return LocalChanges{}, &Conflict{Why: fmt.Sprintf("%s has no local changes", id)}
	case LocalLink:
		return LocalChanges{}, &Conflict{Why: fmt.Sprintf("%s: %s, which Fleet does not replace", id, why)}
	case LocalMissing:
		return LocalChanges{}, &Conflict{Why: fmt.Sprintf("%s is gone", id)}
	}
	dir, edits, err := folderState(filepath.Join(Dir(), id))
	if err != nil {
		return LocalChanges{}, fmt.Errorf("%s: %w", id, err)
	}
	if _, err := r.installedEntry(ctx, reg, rec); err != nil {
		return LocalChanges{}, err
	}
	token, err := r.remember(confirmation{plugin: id, receipt: sum, dir: dir, edits: edits, at: time.Now()})
	if err != nil {
		return LocalChanges{}, err
	}
	return LocalChanges{
		Plugin: id, RegistryName: rec.RegistryName, URL: rec.URL, Version: rec.Version,
		Commit: rec.Commit, Content: rec.Content, Why: why, Token: token,
	}, nil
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

// Discard puts a plugin back as it was installed, if it is just as it was
// when the user confirmed it.
func (r *Registries) Discard(ctx context.Context, in Discard) (_ Discarded, err error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	// What a refusal found, the window shows.
	defer func() {
		if err != nil {
			r.Publish()
		}
	}()
	id := in.Plugin
	c, ok := r.take(in.Token)
	if !ok || c.plugin != id {
		return Discarded{}, &Conflict{Why: fmt.Sprintf("the confirmation to discard changes to %s expired: try again", id)}
	}
	stale := &Conflict{Why: fmt.Sprintf("%s changed since you confirmed: look again", id)}
	// The receipt, the folder and what is in it are as confirmed: at path, the
	// plugin's folder or where it was moved to.
	check := func(path string) (Receipt, Registry, error) {
		rec, sum, ok := readReceipt(id)
		if !ok || sum != c.receipt {
			return Receipt{}, Registry{}, stale
		}
		reg, err := r.find(rec.Registry)
		if err != nil || !sameSource(rec, reg) {
			return Receipt{}, Registry{}, stale
		}
		dir, edits, err := folderState(path)
		if err != nil {
			return Receipt{}, Registry{}, fmt.Errorf("%s: %w", id, err)
		}
		if !os.SameFile(dir, c.dir) || edits != c.edits {
			return Receipt{}, Registry{}, stale
		}
		return rec, reg, nil
	}
	here := filepath.Join(Dir(), id)
	rec, reg, err := check(here)
	if err != nil {
		return Discarded{}, err
	}
	e, err := r.installedEntry(ctx, reg, rec)
	if err != nil {
		return Discarded{}, err
	}
	g, err := r.repo(reg)
	if err != nil {
		return Discarded{}, err
	}
	stage, err := os.MkdirTemp(Dir(), ".registry-")
	if err != nil {
		return Discarded{}, err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, id)
	sums, _, err := unpackEntry(ctx, g, e, staged)
	if err != nil {
		return Discarded{}, fmt.Errorf("%s: %w", id, err)
	}
	if !maps.Equal(sums, rec.Files) {
		return Discarded{}, fmt.Errorf("%s: what was restored is not what was installed", id)
	}
	trash, err := r.Manager.swap(swapPlan{
		id: id, staged: staged, replace: true,
		still: func() error { _, _, err := check(here); return err },
		// What went to the trash is what was confirmed, or it goes back.
		moved: func(trash string) error { _, _, err := check(trash); return err },
		note:  func(string) Receipt { return rec },
	})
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

// folderState is a plugin's folder, the very one, and a digest of what is in
// it: each name, whether a folder or a file, and of a file its content and
// whether it runs. A link or a special file in it is an error: that folder is
// not discarded. It gives up on one far larger than a plugin may be.
func folderState(dir string) (fs.FileInfo, string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, "", err
	}
	if !st.IsDir() {
		return nil, "", errors.New("its folder is a link or not a folder")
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
		if why := oddEntry(rel, d.Type()); why != "" {
			return errors.New(why)
		}
		if d.IsDir() {
			fmt.Fprintf(h, "d %q\n", rel)
			return nil
		}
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
		fmt.Fprintf(h, "f %q %t %s\n", rel, info.Mode()&0o100 != 0, sum)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	// Still the folder that was read.
	if now, err := os.Lstat(dir); err != nil || !os.SameFile(now, st) {
		return nil, "", errors.New("its folder was replaced while it was read")
	}
	return st, hex.EncodeToString(h.Sum(nil)), nil
}

// sumOf is the sha256 of the regular file at p that info describes: it opens
// p, and reads it only if what it opened is that file.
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
