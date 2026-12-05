package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

// A plugin installed from a registry is an ordinary one of ~/.fleet/plugins:
// its folder has the plugin's files, and nothing else. Where it came from is a
// receipt beside the registries, which also has a digest of each file, so that
// one the user changed is never replaced.

func receiptsDir() string          { return filepath.Join(registriesDir(), "installed") }
func receiptPath(id string) string { return filepath.Join(receiptsDir(), id+".json") }

// Receipt is where an installed plugin came from, exactly.
type Receipt struct {
	Plugin string `json:"plugin"`
	// Registry is the registry's ID, and URL and Branch its source: the plugin
	// updates from that source only.
	Registry string `json:"registry"`
	URL      string `json:"url"`
	Branch   string `json:"branch,omitempty"`
	// RegistryName is what the registry called itself then.
	RegistryName string `json:"registryName"`
	// TrackedBranch is the branch it came from.
	TrackedBranch string    `json:"trackedBranch"`
	Commit        string    `json:"commit"`
	Tree          string    `json:"tree"`
	Content       string    `json:"content"`
	Version       string    `json:"version"`
	API           int       `json:"api"`
	InstalledAt   time.Time `json:"installedAt"`
	// Files are the sha256 of each file installed, by its path.
	Files map[string]string `json:"files"`
	// Previous is what this replaced, kept in Trash.
	Previous *Previous `json:"previous,omitempty"`
}

// Previous is the version an update replaced. Moving Trash back is a rollback.
type Previous struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Trash   string `json:"trash"`
}

// ReadReceipt is where the plugin id came from; false of one not installed from
// a registry.
func ReadReceipt(id string) (Receipt, bool) {
	if ValidID(id) != nil {
		return Receipt{}, false
	}
	raw, err := os.ReadFile(receiptPath(id))
	if err != nil {
		return Receipt{}, false
	}
	var r Receipt
	if json.Unmarshal(raw, &r) != nil || r.Plugin != id || r.Registry == "" || r.Files == nil || !objectID.MatchString(r.Commit) || r.Content == "" {
		return Receipt{}, false
	}
	if _, err := parseSemver(r.Version); err != nil {
		return Receipt{}, false
	}
	return r, true
}

func readReceipts() map[string]Receipt {
	out := map[string]Receipt{}
	entries, _ := os.ReadDir(receiptsDir())
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if r, ok := ReadReceipt(id); ok {
			out[id] = r
		}
	}
	return out
}

func writeReceipt(r Receipt) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(receiptsDir(), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(receiptPath(r.Plugin), append(raw, '\n'), 0o600)
}

// forget makes a plugin one of the user's own: it was removed, or replaced by
// one of a zip file.
func forget(id string) { _ = os.Remove(receiptPath(id)) }

// prune forgets where a plugin whose folder is gone came from; not while one
// is being put in its place.
func (m *Manager) prune(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := os.Lstat(filepath.Join(Dir(), id)); errors.Is(err, fs.ErrNotExist) {
		forget(id)
	}
}

// ---- what is there now ---------------------------------------------------------------

// Local states of an installed plugin's folder.
const (
	LocalClean   = "clean"
	LocalChanged = "changed"
	LocalLink    = "link"
	LocalMissing = "missing"
)

// localState is whether the plugin's folder is just what was installed.
func localState(r Receipt) (string, string) {
	dir := filepath.Join(Dir(), r.Plugin)
	st, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return LocalMissing, "its folder is gone"
	case err != nil:
		return LocalChanged, err.Error()
	case st.Mode()&fs.ModeSymlink != 0:
		return LocalLink, "its folder is a link"
	case !st.IsDir():
		return LocalChanged, "it is not a folder"
	}
	seen := map[string]bool{}
	why := ""
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if unshared(d.Name()) {
			// Not installed, so added here; but for what Finder leaves.
			if d.Name() == ".DS_Store" {
				return nil
			}
			why = rel + " was added"
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			why = rel + " is not a file"
			return fs.SkipAll
		}
		want, ok := r.Files[rel]
		if !ok {
			why = rel + " was added"
			return fs.SkipAll
		}
		if len(seen) >= maxSharedFiles {
			why = "it has too many files"
			return fs.SkipAll
		}
		seen[rel] = true
		got, err := fileSum(p)
		if err != nil {
			return err
		}
		if got != want {
			why = rel + " was changed"
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return LocalChanged, err.Error()
	}
	if why != "" {
		return LocalChanged, why
	}
	for rel := range r.Files {
		if !seen[rel] {
			return LocalChanged, rel + " was removed"
		}
	}
	return LocalClean, ""
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxShared+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ---- installing ------------------------------------------------------------------------

// Install asks to install a plugin from a registry, as it was shown: of that
// commit, with that content. Trust is that the user agreed to install from the
// registry, which the first install needs.
type Install struct {
	Registry string `json:"registry"`
	Plugin   string `json:"plugin"`
	Commit   string `json:"commit"`
	Content  string `json:"content"`
	Trust    bool   `json:"trust"`
}

// Conflict is an install or update that would replace what it may not.
type Conflict struct{ Why string }

func (c *Conflict) Error() string { return c.Why }

// Install installs a plugin from a registry, from what was fetched: it never
// fetches, so it is of what the user saw.
func (r *Registries) Install(ctx context.Context, in Install) (Receipt, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	if err := ValidID(in.Plugin); err != nil {
		return Receipt{}, err
	}
	reg, err := r.find(in.Registry)
	if err != nil {
		return Receipt{}, err
	}
	if !reg.Trusted && !in.Trust {
		return Receipt{}, fmt.Errorf("trust %s first: its plugins get the app's full access", label(reg))
	}
	dir := filepath.Join(Dir(), in.Plugin)
	if _, err := os.Lstat(dir); err == nil {
		if old, ok := ReadReceipt(in.Plugin); ok && sameSource(old, reg) {
			return Receipt{}, &Conflict{Why: fmt.Sprintf("%s is already installed from this registry", in.Plugin)}
		} else if ok {
			return Receipt{}, &Conflict{Why: fmt.Sprintf("%s is already installed from %s: delete it first", in.Plugin, old.RegistryName)}
		}
		return Receipt{}, &Conflict{Why: fmt.Sprintf("a local plugin %s exists: delete or rename it first", in.Plugin)}
	}
	rec, err := r.put(ctx, reg, in.Plugin, in.Commit, in.Content, nil)
	if err != nil {
		return Receipt{}, err
	}
	if in.Trust && !reg.Trusted {
		if err := r.edit(func(list []Registry) ([]Registry, error) {
			for i := range list {
				if list[i].ID == reg.ID {
					list[i].Trusted = true
				}
			}
			return list, nil
		}); err != nil {
			r.logf("gui: registry %s: %v", reg.ID, err)
		}
	}
	r.Publish()
	return rec, nil
}

// Update replaces a plugin installed from a registry with the version of it
// that was found, of the registry it came from and no other.
func (r *Registries) Update(ctx context.Context, id, commit, content string) (Receipt, error) {
	r.ops.Lock()
	defer r.ops.Unlock()
	if err := ValidID(id); err != nil {
		return Receipt{}, err
	}
	old, ok := ReadReceipt(id)
	if !ok {
		return Receipt{}, &Conflict{Why: fmt.Sprintf("%s was not installed from a registry", id)}
	}
	reg, err := r.find(old.Registry)
	if err != nil || !sameSource(old, reg) {
		return Receipt{}, &Conflict{Why: removedSource(old)}
	}
	if state, why := localState(old); state != LocalClean {
		return Receipt{}, &Conflict{Why: localChanges(id, why)}
	}
	rec, err := r.put(ctx, reg, id, commit, content, &old)
	if err != nil {
		return Receipt{}, err
	}
	r.Publish()
	return rec, nil
}

func removedSource(rec Receipt) string {
	return fmt.Sprintf("%s came from %s (%s), which was removed", rec.Plugin, rec.RegistryName, rec.URL)
}

func localChanges(id, why string) string {
	return fmt.Sprintf("%s has local changes (%s): discard them first", id, why)
}

func sameSource(rec Receipt, reg Registry) bool {
	return rec.Registry == reg.ID && rec.URL == reg.URL && rec.Branch == reg.Branch
}

func label(reg Registry) string {
	if reg.Name != "" {
		return reg.Name
	}
	return reg.URL
}

// put stages a plugin of a registry and puts it in place, instead of old's.
func (r *Registries) put(ctx context.Context, reg Registry, id, commit, content string, old *Receipt) (Receipt, error) {
	cat, g, err := r.catalogAt(ctx, reg, commit)
	if err != nil {
		return Receipt{}, err
	}
	e := cat.find(id)
	switch {
	case e == nil:
		return Receipt{}, fmt.Errorf("%s does not offer %s at %s", label(reg), id, shortCommit(commit))
	case e.Content != content:
		return Receipt{}, fmt.Errorf("%s changed since it was shown: refresh and try again", id)
	case e.State == EntryIncompatible:
		return Receipt{}, fmt.Errorf("%s %s: %s", id, e.Version, e.Problem)
	case e.State != EntryOK:
		return Receipt{}, fmt.Errorf("%s cannot be installed: %s", id, e.Problem)
	}
	if old != nil {
		switch c := compareSemver(e.Version, old.Version); {
		case old.Content == e.Content:
			return Receipt{}, fmt.Errorf("%s %s is installed already", id, e.Version)
		case c == 0:
			return Receipt{}, fmt.Errorf("%s changed in %s but kept version %s: not an update", id, label(reg), e.Version)
		case c < 0:
			return Receipt{}, fmt.Errorf("%s %s in %s is older than the installed %s", id, e.Version, label(reg), old.Version)
		}
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return Receipt{}, err
	}
	// Staged out of sight of the GUI, which loads what appears.
	stage, err := os.MkdirTemp(Dir(), ".registry-")
	if err != nil {
		return Receipt{}, err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, id)
	sums, err := unpackEntry(ctx, g, e, staged)
	if err != nil {
		return Receipt{}, fmt.Errorf("%s: %w", id, err)
	}
	raw, err := os.ReadFile(filepath.Join(staged, ManifestName))
	if err != nil {
		return Receipt{}, err
	}
	if p := parse(id, raw, nil); len(p.Errors) > 0 || p.Version != e.Version || p.API != e.API {
		return Receipt{}, fmt.Errorf("%s: what was unpacked is not what was listed", id)
	}
	t, _ := readTip(reg.ID)
	branch := t.Branch
	if reg.Branch != "" {
		branch = reg.Branch
	}
	rec := Receipt{
		Plugin: id, Registry: reg.ID, URL: reg.URL, Branch: reg.Branch, RegistryName: firstNonEmpty(cat.Name, reg.Name, reg.URL),
		TrackedBranch: branch, Commit: commit, Tree: e.Tree, Content: e.Content, Version: e.Version, API: e.API,
		InstalledAt: time.Now().UTC(), Files: sums,
	}
	if old != nil {
		rec.Previous = &Previous{Version: old.Version, Commit: old.Commit}
	}
	// What was checked before staging may have changed meanwhile: by a zip
	// file's import, an edit, another GUI.
	still := func() error {
		if old == nil {
			return nil
		}
		cur, ok := ReadReceipt(id)
		if !ok || cur.Commit != old.Commit || cur.Content != old.Content || !sameSource(cur, reg) {
			return &Conflict{Why: fmt.Sprintf("%s changed during the update: try again", id)}
		}
		if state, why := localState(cur); state != LocalClean {
			return &Conflict{Why: localChanges(id, why)}
		}
		return nil
	}
	note := func(trash string) Receipt {
		if rec.Previous != nil {
			rec.Previous.Trash = trash
		}
		return rec
	}
	if _, err := r.Manager.swap(id, staged, old != nil, still, note); err != nil {
		return Receipt{}, err
	}
	// Kept in the cache for as long as it is installed: discarding local
	// changes puts back just this.
	if err := g.pin(ctx, installedRef(id), commit); err != nil {
		r.logf("gui: registry %s: %v", reg.ID, err)
	}
	r.Manager.Look()
	return rec, nil
}

func firstNonEmpty(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

// unpackEntry writes a registry plugin's files to a folder, and answers with
// the sha256 of each.
func unpackEntry(ctx context.Context, g gitRepo, e *Entry, to string) (map[string]string, error) {
	if e.Files > maxSharedFiles || e.Size > maxShared {
		return nil, tooMuch()
	}
	sums := map[string]string{}
	left := int64(maxShared)
	err := g.readBlobs(ctx, e.files, func(f treeEntry, r io.Reader) error {
		rel := pathOf(e.ID, f)
		if !filepath.IsLocal(filepath.FromSlash(rel)) || hidden(rel) || fileMode(f.Mode) == "" || sums[rel] != "" {
			return fmt.Errorf("%s cannot be installed", rel)
		}
		if left -= f.Size; left < 0 {
			return tooMuch()
		}
		target := filepath.Join(to, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if fileMode(f.Mode) == "755" {
			mode = 0o755
		}
		w, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), r)
		if err = errors.Join(err, w.Close()); err != nil {
			return err
		}
		if n != f.Size {
			return fmt.Errorf("%s is not the size it was listed as", rel)
		}
		sums[rel] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if sums[ManifestName] == "" {
		return nil, fmt.Errorf("it has no %s", ManifestName)
	}
	return sums, nil
}

// swap puts a staged plugin where it belongs, unseen by a look, with the
// receipt note gives; the folder it replaces, which still must hold, goes to
// the trash, which note is told of and swap answers. If any of it fails, all
// of it is undone.
func (m *Manager) swap(id, staged string, replace bool, still func() error, note func(trash string) Receipt) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := still(); err != nil {
		return "", err
	}
	dir := filepath.Join(Dir(), id)
	old := ""
	if _, err := os.Lstat(dir); err == nil {
		if !replace {
			return "", &Conflict{Why: fmt.Sprintf("a plugin %s appeared meanwhile", id)}
		}
		if old, err = toTrash(id); err != nil {
			return "", err
		}
	} else if replace {
		return "", &Conflict{Why: fmt.Sprintf("%s is gone meanwhile", id)}
	}
	restore := func() error {
		if old == "" {
			return nil
		}
		if err := os.Rename(old, dir); err != nil {
			return fmt.Errorf("the plugin it replaced is in %s: %w", old, err)
		}
		return nil
	}
	if err := os.Rename(staged, dir); err != nil {
		return "", errors.Join(err, restore())
	}
	if err := writeReceipt(note(old)); err != nil {
		// Back to the stage, which goes; and the old one back in place.
		if undo := os.Rename(dir, staged); undo != nil {
			return "", errors.Join(err, undo)
		}
		return "", errors.Join(fmt.Errorf("could not note where %s came from: %w", id, err), restore())
	}
	return old, nil
}
