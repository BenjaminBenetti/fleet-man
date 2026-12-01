package plugins

import (
	"context"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	// pollInterval is how often the plugins are looked at for changes.
	pollInterval = 400 * time.Millisecond
	// maxFiles bounds what is looked at in one plugin.
	maxFiles = 4000
)

// Info is a plugin as the GUI's window sees it.
type Info struct {
	Plugin
	// Hash names the last bundle that was built, which an error of a later
	// build does not take away.
	Hash    string    `json:"hash"`
	BuiltAt time.Time `json:"builtAt"`
}

// Snapshot is all plugins.
type Snapshot struct {
	Dir     string `json:"dir"`
	Plugins []Info `json:"plugins"`
	// Problem is why they cannot be listed, or checked.
	Problem string `json:"problem,omitempty"`
}

// Manager builds the plugins and builds them again when they change.
type Manager struct {
	// Changed receives every new Snapshot.
	Changed func(Snapshot)
	Logf    func(format string, args ...any)

	mu    sync.Mutex
	items map[string]*item
	last  Snapshot
}

type item struct {
	// built is the signature of the files that were built last, seen that of
	// the last look.
	built, seen uint64
	info        Info
	status      Status
}

// Run looks for changes until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	m.look(true)
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.look(false)
		}
	}
}

// Look builds what changed now, without waiting for it to settle.
func (m *Manager) Look() { m.look(true) }

func (m *Manager) look(now bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := Snapshot{Dir: Dir(), Plugins: []Info{}}
	found, err := Scan()
	if err != nil {
		snap.Problem = err.Error()
	}
	if m.items == nil {
		m.items = map[string]*item{}
	}
	var exports Exports
	loaded := false
	gone := map[string]bool{}
	for id := range m.items {
		gone[id] = true
	}
	for _, p := range found {
		delete(gone, p.ID)
		it := m.items[p.ID]
		sig := signature(p.Dir)
		if it == nil {
			it = &item{}
			m.items[p.ID] = it
			it.seen = sig
			if !now {
				// It may still be on its way to disk.
				continue
			}
		}
		settled := now || sig == it.seen
		it.seen = sig
		if it.built == sig || !settled {
			if it.built != 0 {
				snap.Plugins = append(snap.Plugins, it.info)
			}
			continue
		}
		if !loaded {
			loaded = true
			if exports, err = LoadExports(); err != nil {
				snap.Problem = err.Error()
			}
		}
		m.build(it, p, exports)
		it.built = sig
		snap.Plugins = append(snap.Plugins, it.info)
	}
	for id := range gone {
		delete(m.items, id)
	}
	if reflect.DeepEqual(snap, m.last) {
		return
	}
	m.last = snap
	if m.Changed != nil {
		m.Changed(snap)
	}
}

func (m *Manager) build(it *item, p Plugin, exports Exports) {
	b := Build(p, exports)
	if len(b.Errors) == 0 {
		if err := b.Write(p.ID); err != nil {
			b.Errors = append(b.Errors, Problem{Text: err.Error()})
		}
	}
	p.Problems(b.Problems)
	now := time.Now().UTC()
	it.info = Info{Plugin: p, Hash: it.info.Hash, BuiltAt: now}
	if len(b.Errors) == 0 {
		it.info.Hash = b.Hash
	}
	st := it.status
	st.ID = p.ID
	st.Build = Built{At: now, OK: len(b.Errors) == 0, Hash: b.Hash, Problems: b.Problems}
	it.status = st
	m.write(it)
}

// Problems makes found those of the plugin.
func (p *Plugin) Problems(found Problems) {
	p.Errors, p.Warnings = []Problem{}, []Problem{}
	p.Errors = append(p.Errors, found.Errors...)
	p.Warnings = append(p.Warnings, found.Warnings...)
}

func (m *Manager) write(it *item) {
	if err := it.status.write(); err != nil && m.Logf != nil {
		m.Logf("gui: plugin %s: %v", it.status.ID, err)
	}
}

// Report is what the window tells about a plugin.
type Report struct {
	ID   string `json:"id"`
	Hash string `json:"hash"`
	// Kind is "loaded", "failed", "off" or "runtime".
	Kind    string `json:"kind"`
	Pane    string `json:"pane"`
	Message string `json:"message"`
	Stack   string `json:"stack"`
}

// Report notes it down in the plugin's status.
func (m *Manager) Report(r Report) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it := m.items[r.ID]
	if it == nil {
		return fmt.Errorf("no plugin %q", r.ID)
	}
	now := time.Now().UTC()
	switch r.Kind {
	case "loaded", "failed", "off":
		it.status.Window = &Window{At: now, Hash: r.Hash, State: r.Kind, Message: r.Message, Stack: r.Stack}
		it.status.Runtime = nil
	case "runtime":
		list := append(it.status.Runtime, RuntimeError{At: now, Pane: r.Pane, Message: r.Message, Stack: r.Stack})
		it.status.Runtime = list[max(0, len(list)-maxRuntimeErrors):]
	default:
		return fmt.Errorf("unknown report %q", r.Kind)
	}
	m.write(it)
	return nil
}

// signature changes whenever a plugin's files do.
func signature(dir string) uint64 {
	h := fnv.New64a()
	// Walk does not follow a link it starts at.
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		root = dir
	}
	files := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file that went away changes the signature by itself
		}
		name := d.Name()
		if path != root && (strings.HasPrefix(name, ".") || name == "node_modules") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if files++; files > maxFiles {
			return fs.SkipAll
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil //nolint:nilerr // likewise
		}
		fmt.Fprintf(h, "%s|%d|%d\n", path, st.Size(), st.ModTime().UnixNano())
		return nil
	})
	// 0 stands for not built.
	return h.Sum64() | 1
}
