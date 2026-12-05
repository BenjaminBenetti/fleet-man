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
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
)

// A plugin registry is a Git repository that has a .fleet/registry.json and,
// in .fleet/plugins, a folder for each plugin it offers, as one is in
// ~/.fleet/plugins. The user adds one by its address; the GUI lists what it
// offers, installs one of them on request, and tells when there is a newer
// version of one it installed. It never installs or updates by itself.
//
// What fleet keeps of registries is out of the plugins folder:
//
//	~/.fleet/gui/registries/registries.json   the registries the user added
//	~/.fleet/gui/registries/cache/<id>.git    what was fetched of each (bare)
//	~/.fleet/gui/registries/installed/<id>.json  where an installed plugin came from

const (
	// RegistryFormat is the version of .fleet/registry.json this fleet reads.
	RegistryFormat = 1
	registryFile   = ".fleet/registry.json"
	registryDir    = ".fleet/plugins"
	// maxRegistryFile bounds .fleet/registry.json.
	maxRegistryFile = 64 << 10
	// maxCatalog bounds the plugins one registry lists.
	maxCatalog = 1000
	// maxEntryManifest bounds a registry plugin's plugin.json, and
	// maxCatalogManifests all of them in one registry: a catalog is held, and
	// sent to the window, whole.
	maxEntryManifest    = 64 << 10
	maxCatalogManifests = 4 << 20
	// maxPanes bounds the panes a registry's plugin lists.
	maxPanes = 32
)

func registriesDir() string     { return filepath.Join(fleetpaths.Dir(), "gui", "registries") }
func registriesPath() string    { return filepath.Join(registriesDir(), "registries.json") }
func cacheDir(id string) string { return filepath.Join(registriesDir(), "cache", id+".git") }

// Registry is one the user added.
type Registry struct {
	// ID is of its address and branch: the same source added again is the same
	// registry, another is another, whatever either calls itself.
	ID  string `json:"id"`
	URL string `json:"url"`
	// Branch is the one followed; "" is the repository's default branch.
	Branch string `json:"branch,omitempty"`
	// Name is what it called itself when it was last read.
	Name    string    `json:"name"`
	AddedAt time.Time `json:"addedAt"`
	// Trusted is that the user agreed to install from it.
	Trusted bool `json:"trusted,omitempty"`
}

func registryID(src, branch string) string {
	sum := sha256.Sum256([]byte(src + "\n" + branch))
	return hex.EncodeToString(sum[:6])
}

type registriesFile struct {
	Registries []Registry `json:"registries"`
}

func loadRegistries() ([]Registry, error) {
	raw, err := os.ReadFile(registriesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f registriesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", registriesPath(), err)
	}
	return f.Registries, nil
}

func saveRegistries(list []Registry) error {
	raw, err := json.MarshalIndent(registriesFile{Registries: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(registriesDir(), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(registriesPath(), append(raw, '\n'), 0o600)
}

// ---- what a registry offers ---------------------------------------------------------

// RegistryInfo is its .fleet/registry.json.
type RegistryInfo struct {
	FormatVersion int    `json:"formatVersion"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
}

func parseRegistryInfo(raw []byte) (RegistryInfo, error) {
	var info RegistryInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, fmt.Errorf("%s: %v", registryFile, err)
	}
	switch {
	case info.FormatVersion == 0:
		return info, fmt.Errorf("%s has no formatVersion", registryFile)
	case info.FormatVersion != RegistryFormat:
		return info, fmt.Errorf("unsupported registry format %d in %s (this Fleet reads %d)", info.FormatVersion, registryFile, RegistryFormat)
	case strings.TrimSpace(info.Name) == "":
		return info, fmt.Errorf("%s has no name", registryFile)
	case len(info.Name) > 100 || len(info.Description) > 2000:
		return info, fmt.Errorf("%s: its name or description is too long", registryFile)
	}
	return info, nil
}

// Entry states.
const (
	EntryOK = "ok"
	// EntryIncompatible is a valid plugin for a newer plugin API.
	EntryIncompatible = "incompatible"
	// EntryInvalid cannot be installed: why is its Problem.
	EntryInvalid = "invalid"
)

// Entry is a plugin a registry offers.
type Entry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Author      string `json:"author,omitempty"`
	Icon        string `json:"icon,omitempty"`
	API         int    `json:"api,omitempty"`
	Panes       []Pane `json:"panes,omitempty"`
	State       string `json:"state"`
	Problem     string `json:"problem,omitempty"`
	// Files and Size are what would be installed.
	Files int   `json:"files"`
	Size  int64 `json:"size"`
	// Tree is the git object of its folder.
	Tree string `json:"tree,omitempty"`
	// Content names what would be installed, and nothing else: a commit that
	// changes no file of it leaves it as it is.
	Content string `json:"content,omitempty"`

	files []treeEntry
}

// Catalog is what a registry offers at a commit.
type Catalog struct {
	Commit string `json:"commit"`
	RegistryInfo
	Plugins []Entry `json:"plugins"`
}

func (c *Catalog) find(id string) *Entry {
	for i := range c.Plugins {
		if c.Plugins[i].ID == id {
			return &c.Plugins[i]
		}
	}
	return nil
}

// fileMode is that of an installed file, of its git mode; "" of what is not one.
func fileMode(gitMode string) string {
	switch gitMode {
	case "100644":
		return "644"
	case "100755":
		return "755"
	}
	return ""
}

// readCatalog reads what a registry offers at a commit, from what was fetched.
// Nothing of a plugin is run, and only metadata is read.
func readCatalog(ctx context.Context, g gitRepo, commit string) (*Catalog, error) {
	all, err := g.listTree(ctx, commit, ".fleet")
	if err != nil {
		return nil, err
	}
	c := &Catalog{Commit: commit, Plugins: []Entry{}}
	var info *treeEntry
	byID := map[string]*Entry{}
	var order []string
	for i := range all {
		e := all[i]
		if e.Path == registryFile {
			info = &all[i]
			continue
		}
		rest, ok := strings.CutPrefix(e.Path, registryDir+"/")
		if !ok {
			continue
		}
		id, inner, nested := strings.Cut(rest, "/")
		if strings.HasPrefix(id, ".") {
			continue
		}
		p := byID[id]
		if p == nil {
			if len(order) >= maxCatalog {
				return nil, fmt.Errorf("the registry lists more than %d plugins", maxCatalog)
			}
			p = &Entry{ID: id, Name: id, State: EntryOK}
			byID[id] = p
			order = append(order, id)
		}
		if !nested {
			p.Tree = e.OID
			if e.Type != "tree" {
				p.invalid("%s/%s is not a folder", registryDir, id)
			}
			continue
		}
		if e.Type == "tree" || hidden(inner) {
			continue
		}
		switch {
		case e.Type == "commit":
			p.invalid("%s is a submodule, which a registry's plugin cannot have", inner)
		case fileMode(e.Mode) == "":
			p.invalid("%s is a link, which a registry's plugin cannot have", inner)
		case !filepath.IsLocal(filepath.FromSlash(inner)):
			p.invalid("%s is not a path in its folder", inner)
		default:
			p.files = append(p.files, e)
			p.Files++
			p.Size += e.Size
		}
	}
	if info == nil || info.Type != "blob" || fileMode(info.Mode) == "" {
		return nil, fmt.Errorf("not a Fleet plugin registry: no %s", registryFile)
	}
	if info.Size > maxRegistryFile {
		return nil, fmt.Errorf("%s is too large", registryFile)
	}
	want := []treeEntry{*info}
	var manifestBytes int64
	for _, id := range order {
		p := byID[id]
		if err := ValidID(id); err != nil {
			p.invalid("the folder names the plugin: %v", err)
		}
		if p.Files > maxSharedFiles || p.Size > maxShared {
			p.invalid("it is too large: %d MB and %d files at most", maxShared>>20, maxSharedFiles)
		}
		for _, f := range p.files {
			if f.Path == registryDir+"/"+id+"/"+ManifestName {
				switch {
				case f.Size > maxEntryManifest:
					p.invalid("its %s is larger than %d KB", ManifestName, maxEntryManifest>>10)
				case manifestBytes+f.Size > maxCatalogManifests:
					p.invalid("the registry's %s files are larger than %d MB in all", ManifestName, maxCatalogManifests>>20)
				case p.State != EntryInvalid:
					manifestBytes += f.Size
					want = append(want, f)
				}
			}
		}
		p.Content = contentID(id, p.files)
	}
	raws := map[string][]byte{}
	err = g.readBlobs(ctx, want, func(e treeEntry, r io.Reader) error {
		raw, err := io.ReadAll(r)
		raws[e.Path] = raw
		return err
	})
	if err != nil {
		return nil, err
	}
	if c.RegistryInfo, err = parseRegistryInfo(raws[registryFile]); err != nil {
		return nil, err
	}
	for _, id := range order {
		p := byID[id]
		raw, ok := raws[registryDir+"/"+id+"/"+ManifestName]
		if !ok && p.State != EntryInvalid {
			p.invalid("it has no %s", ManifestName)
		}
		if ok {
			p.describe(raw)
		}
		c.Plugins = append(c.Plugins, *p)
	}
	sort.Slice(c.Plugins, func(i, j int) bool { return c.Plugins[i].ID < c.Plugins[j].ID })
	return c, nil
}

func (p *Entry) invalid(format string, args ...any) {
	if p.State != EntryInvalid {
		p.State, p.Problem = EntryInvalid, fmt.Sprintf(format, args...)
		if len(p.Problem) > 500 {
			p.Problem = p.Problem[:500] + "…"
		}
	}
	// What a broken manifest says is not shown.
	p.Name, p.Description, p.Author, p.Icon, p.Panes = p.ID, "", "", "", nil
}

// describe reads a registry plugin's manifest. Unlike one of a local plugin,
// it must say its name, version and API.
func (p *Entry) describe(raw []byte) {
	pl := parse(p.ID, raw, nil)
	m := pl.Manifest
	p.Name, p.Description, p.Version, p.Author, p.Icon, p.API, p.Panes = m.Name, m.Description, m.Version, m.Author, m.Icon, m.API, m.Panes
	var given map[string]json.RawMessage
	if json.Unmarshal(raw, &given) != nil {
		p.Name = p.ID
		p.invalid("%s", firstText(pl.Errors, "its plugin.json is not JSON"))
		return
	}
	var api int
	switch {
	case given["name"] == nil || strings.TrimSpace(m.Name) == "":
		p.invalid("its plugin.json does not name it")
	case given["version"] == nil:
		p.invalid("its plugin.json has no version")
	case given["api"] == nil || json.Unmarshal(given["api"], &api) != nil || api < 1:
		p.invalid("its plugin.json does not say which plugin API it is for (\"api\": %d)", APIVersion)
	}
	if p.State == EntryInvalid {
		return
	}
	switch {
	case len(m.Name) > 100 || len(m.Author) > 100 || len(m.Icon) > 64 || len(m.Description) > 1000:
		p.invalid("its name, author, icon or description is too long")
		return
	case len(m.Panes) > maxPanes:
		p.invalid("it has more than %d panes", maxPanes)
		return
	}
	for _, x := range m.Panes {
		if len(x.Title) > 100 || len(x.Description) > 1000 || len(x.Icon) > 64 || len(x.Export) > 100 {
			p.invalid("pane %q: its title, description, icon or export is too long", x.ID)
			return
		}
	}
	if _, err := parseSemver(m.Version); err != nil {
		p.invalid("%v", err)
		return
	}
	var others []Problem
	for _, x := range pl.Errors {
		if x.Text != apiProblem(m.API) {
			others = append(others, x)
		}
	}
	if len(others) > 0 {
		p.invalid("%s", others[0].Text)
		return
	}
	if m.API > APIVersion {
		p.State, p.Problem = EntryIncompatible, apiProblem(m.API)
	}
}

func firstText(list []Problem, otherwise string) string {
	if len(list) > 0 {
		return list[0].Text
	}
	return otherwise
}

// contentID names the files that would be installed: their paths, modes and
// contents.
func contentID(id string, files []treeEntry) string {
	lines := make([]string, 0, len(files))
	prefix := registryDir + "/" + id + "/"
	for _, f := range files {
		lines = append(lines, strings.TrimPrefix(f.Path, prefix)+"\x00"+fileMode(f.Mode)+"\x00"+f.OID)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// ---- the registries -----------------------------------------------------------------

// Registries keeps the user's registries, and what was fetched of them.
type Registries struct {
	// Manager is the GUI's plugins, that it installs into.
	Manager *Manager
	// Changed receives every new snapshot.
	Changed func(RegistrySnapshot)
	Logf    func(format string, args ...any)

	mu       sync.Mutex
	flights  map[string]*flight
	failed   map[string]failure
	catalogs map[string]*Catalog
	// modes are of the files of installs whose receipts do not say.
	modes map[string]map[string]string
	// confirms are the discards a user is being asked to confirm.
	confirms map[string]confirmation
	checking bool
	kicks    chan struct{}
	// ops serializes what changes the plugins folder.
	ops sync.Mutex
	// published serializes Publish.
	published sync.Mutex
	// fetches counts what was fetched from a registry's host.
	fetches atomic.Int64
}

type flight struct {
	done chan struct{}
	err  error
}

type failure struct {
	At    time.Time
	Error string
}

// tip is what was fetched last of a registry, in its cache.
type tip struct {
	Commit    string    `json:"commit"`
	Branch    string    `json:"branch"`
	FetchedAt time.Time `json:"fetchedAt"`
	// CleanedAt is when the cache was last rid of what is long unused.
	CleanedAt time.Time `json:"cleanedAt,omitzero"`
}

// cleanEvery is how often a registry's cache is cleaned. What no ref keeps
// stays for two weeks, so a version that was shown can still be installed.
const cleanEvery = 7 * 24 * time.Hour

func tipPath(id string) string { return filepath.Join(cacheDir(id), "fleet-tip.json") }

func readTip(id string) (tip, bool) {
	var t tip
	raw, err := os.ReadFile(tipPath(id))
	if err != nil || json.Unmarshal(raw, &t) != nil || !objectID.MatchString(t.Commit) {
		return tip{}, false
	}
	return t, true
}

func (r *Registries) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func (r *Registries) repo(reg Registry) (gitRepo, error) {
	src, err := parseSource(reg.URL)
	if err != nil {
		return gitRepo{}, err
	}
	return gitRepo{dir: cacheDir(reg.ID), src: src}, nil
}

// List is the registries the user added.
func (r *Registries) List() ([]Registry, error) { return loadRegistries() }

func (r *Registries) find(id string) (Registry, error) {
	list, err := loadRegistries()
	if err != nil {
		return Registry{}, err
	}
	for _, reg := range list {
		if reg.ID == id {
			return reg, nil
		}
	}
	return Registry{}, fmt.Errorf("no registry %q: it may have been removed", id)
}

// Add adds a registry by its address, and a branch to follow instead of the
// default one. It is fetched first: what is not a registry is not added.
func (r *Registries) Add(ctx context.Context, address, branch string) (Registry, error) {
	src, err := parseSource(address)
	if err != nil {
		return Registry{}, err
	}
	if branch = strings.TrimSpace(branch); branch != "" {
		if err := validBranch(branch); err != nil {
			return Registry{}, err
		}
	}
	reg := Registry{ID: registryID(src.URL, branch), URL: src.URL, Branch: branch, AddedAt: time.Now().UTC()}
	list, err := loadRegistries()
	if err != nil {
		return Registry{}, err
	}
	if slices.ContainsFunc(list, func(x Registry) bool { return x.ID == reg.ID }) {
		return Registry{}, fmt.Errorf("%s is added already", src.URL)
	}
	if err := r.fetch(ctx, reg); err != nil {
		_ = os.RemoveAll(cacheDir(reg.ID))
		return Registry{}, err
	}
	if cat := r.catalog(ctx, reg); cat != nil {
		reg.Name = cat.Name
	}
	r.mu.Lock()
	delete(r.failed, reg.ID)
	r.mu.Unlock()
	if err := r.edit(func(list []Registry) ([]Registry, error) {
		if slices.ContainsFunc(list, func(x Registry) bool { return x.ID == reg.ID }) {
			return nil, fmt.Errorf("%s is added already", src.URL)
		}
		return append(list, reg), nil
	}); err != nil {
		return Registry{}, err
	}
	r.Publish()
	return reg, nil
}

// editMu serializes changes of registries.json.
var editMu sync.Mutex

func (r *Registries) edit(fn func([]Registry) ([]Registry, error)) error {
	editMu.Lock()
	defer editMu.Unlock()
	list, err := loadRegistries()
	if err != nil {
		return err
	}
	if list, err = fn(list); err != nil {
		return err
	}
	return saveRegistries(list)
}

// Remove forgets a registry and what was fetched of it. The plugins installed
// from it stay, and say where they came from.
func (r *Registries) Remove(id string) error {
	found := false
	if err := r.edit(func(list []Registry) ([]Registry, error) {
		out := slices.DeleteFunc(list, func(x Registry) bool { return x.ID == id })
		found = len(out) != len(list)
		return out, nil
	}); err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no registry %q", id)
	}
	r.mu.Lock()
	delete(r.catalogs, id)
	delete(r.failed, id)
	r.mu.Unlock()
	if err := os.RemoveAll(cacheDir(id)); err != nil {
		r.logf("gui: registry %s: %v", id, err)
	}
	r.Publish()
	return nil
}

// Refresh fetches a registry now.
func (r *Registries) Refresh(ctx context.Context, id string) error {
	reg, err := r.find(id)
	if err != nil {
		return err
	}
	err = r.fetch(ctx, reg)
	r.Publish()
	return err
}

// fetch fetches a registry, or waits for the fetch of it that is under way.
func (r *Registries) fetch(ctx context.Context, reg Registry) error {
	r.mu.Lock()
	if r.flights == nil {
		r.flights = map[string]*flight{}
	}
	if f := r.flights[reg.ID]; f != nil {
		r.mu.Unlock()
		select {
		case <-f.done:
			return f.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	r.flights[reg.ID] = f
	r.mu.Unlock()
	r.Publish()

	f.err = r.fetchNow(ctx, reg)
	r.mu.Lock()
	delete(r.flights, reg.ID)
	if r.failed == nil {
		r.failed = map[string]failure{}
	}
	if f.err != nil {
		r.failed[reg.ID] = failure{At: time.Now().UTC(), Error: f.err.Error()}
	} else {
		delete(r.failed, reg.ID)
	}
	r.mu.Unlock()
	close(f.done)
	return f.err
}

func (r *Registries) fetchNow(ctx context.Context, reg Registry) error {
	g, err := r.repo(reg)
	if err != nil {
		return err
	}
	if err := g.init(ctx); err != nil {
		return err
	}
	branch := reg.Branch
	r.fetches.Add(1)
	if branch == "" {
		if branch, err = g.defaultBranch(ctx); err != nil {
			return err
		}
	}
	commit, err := g.fetch(ctx, branch)
	if err != nil {
		return err
	}
	// What is not a registry, or one of a format this fleet does not read,
	// does not replace what was read before.
	cat, err := readCatalog(ctx, g, commit)
	if err != nil {
		return err
	}
	if err := g.pin(ctx, "refs/fleet/tip", commit); err != nil {
		return err
	}
	r.pinInstalled(ctx, g, reg)
	now := time.Now().UTC()
	next := tip{Commit: commit, Branch: branch, FetchedAt: now, CleanedAt: now}
	if before, ok := readTip(reg.ID); ok && now.Sub(before.CleanedAt) < cleanEvery {
		next.CleanedAt = before.CleanedAt
	} else if ok {
		if _, err := g.run(ctx, gitFetchTimeout, nil, "gc", "--quiet", "--prune=2.weeks.ago"); err != nil {
			r.logf("gui: registry %s: %v", reg.ID, err)
		}
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(tipPath(reg.ID), raw, 0o600); err != nil {
		return err
	}
	r.mu.Lock()
	if r.catalogs == nil {
		r.catalogs = map[string]*Catalog{}
	}
	r.catalogs[reg.ID] = cat
	r.mu.Unlock()
	if cat.Name != reg.Name {
		_ = r.edit(func(list []Registry) ([]Registry, error) {
			for i := range list {
				if list[i].ID == reg.ID {
					list[i].Name = cat.Name
				}
			}
			return list, nil
		})
	}
	return nil
}

// installedRefs pin, in a registry's cache, the commit each plugin installed
// from it is of, so that cleaning the cache keeps what discarding local
// changes restores.
const installedRefs = "refs/fleet/installed/"

func installedRef(id string) string { return installedRefs + id }

// pinInstalled pins the commits of the plugins installed from reg, and no
// others: of plugins installed before pins were, too.
func (r *Registries) pinInstalled(ctx context.Context, g gitRepo, reg Registry) {
	want := map[string]string{}
	for id, rec := range readReceipts() {
		if sameSource(rec, reg) {
			want[id] = rec.Commit
		}
	}
	if out, err := g.run(ctx, gitReadTimeout, nil, "for-each-ref", "--format=%(refname)", installedRefs); err == nil {
		for _, ref := range strings.Fields(string(out)) {
			if _, ok := want[strings.TrimPrefix(ref, installedRefs)]; !ok {
				if _, err := g.run(ctx, gitReadTimeout, nil, "update-ref", "-d", ref); err != nil {
					r.logf("gui: registry %s: %v", reg.ID, err)
				}
			}
		}
	}
	for id, commit := range want {
		if _, err := g.commit(ctx, commit); err == nil {
			if err := g.pin(ctx, installedRef(id), commit); err != nil {
				r.logf("gui: registry %s: %v", reg.ID, err)
			}
		}
	}
}

// catalog is what a registry offered when it was fetched last, nil if it never
// was. It reads the cache, and never the network.
func (r *Registries) catalog(ctx context.Context, reg Registry) *Catalog {
	t, ok := readTip(reg.ID)
	if !ok {
		return nil
	}
	r.mu.Lock()
	cat := r.catalogs[reg.ID]
	r.mu.Unlock()
	if cat != nil && cat.Commit == t.Commit {
		return cat
	}
	g, err := r.repo(reg)
	if err != nil {
		return nil
	}
	if cat, err = readCatalog(ctx, g, t.Commit); err != nil {
		r.logf("gui: registry %s: %v", reg.ID, err)
		return nil
	}
	r.mu.Lock()
	if r.catalogs == nil {
		r.catalogs = map[string]*Catalog{}
	}
	r.catalogs[reg.ID] = cat
	r.mu.Unlock()
	return cat
}

// catalogAt is what a registry offered at a commit that was fetched.
func (r *Registries) catalogAt(ctx context.Context, reg Registry, commit string) (*Catalog, gitRepo, error) {
	g, err := r.repo(reg)
	if err != nil {
		return nil, g, err
	}
	if !objectID.MatchString(commit) {
		return nil, g, fmt.Errorf("%q is not a commit id", commit)
	}
	if _, err := os.Stat(g.dir); err != nil {
		return nil, g, errors.New("not fetched yet: refresh it")
	}
	if _, err := g.commit(ctx, commit); err != nil {
		return nil, g, errors.New("that version of the registry is gone: refresh and try again")
	}
	if cat := r.catalog(ctx, reg); cat != nil && cat.Commit == commit {
		return cat, g, nil
	}
	cat, err := readCatalog(ctx, g, commit)
	return cat, g, err
}

// shortCommit is how a commit is shown.
func shortCommit(c string) string { return c[:min(len(c), 12)] }

// pathOf is a registry file's path in a plugin's folder.
func pathOf(id string, e treeEntry) string {
	return path.Clean(strings.TrimPrefix(e.Path, registryDir+"/"+id+"/"))
}
