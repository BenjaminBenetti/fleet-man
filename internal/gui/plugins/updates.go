package plugins

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// While the GUI runs it looks for newer versions of the plugins it installed
// from registries: when it starts, every CheckInterval after the last look,
// and when asked (Kick), as the Plugins page does when it opens. A look
// fetches each registry that a plugin came from once, all at the same time,
// and installs nothing: an update is the user's click.

// CheckInterval is how often the registries are looked at for updates.
const CheckInterval = 4 * time.Hour

// Update states of an installed plugin.
const (
	// UpdateCurrent is that the registry has just what is installed.
	UpdateCurrent = "current"
	// UpdateAvailable is a newer version, which this fleet can run.
	UpdateAvailable = "available"
	// UpdateIncompatible is a newer version for a newer plugin API.
	UpdateIncompatible = "incompatible"
	// UpdateUnversioned is a change to the plugin under the same version.
	UpdateUnversioned = "unversioned"
	// UpdateOlder is a lower version than the one installed.
	UpdateOlder = "older"
	// UpdateMissing is that the registry no longer has the plugin.
	UpdateMissing = "missing"
	// UpdateInvalid is that the registry's plugin is broken.
	UpdateInvalid = "invalid"
	// UpdateUnknown is that the registry was never fetched.
	UpdateUnknown = "unknown"
	// UpdateRemoved is that its registry is not one of the user's any more, or
	// is another source under the same name.
	UpdateRemoved = "removed"
)

// RegistrySnapshot is all the GUI's window shows of registries.
type RegistrySnapshot struct {
	Registries []RegistryView `json:"registries"`
	// Installed are the plugins installed from registries, by their id.
	Installed map[string]InstalledView `json:"installed"`
	// Checking is that a look for updates is under way.
	Checking bool   `json:"checking"`
	Problem  string `json:"problem,omitempty"`
}

// RegistryView is a registry and what it offers.
type RegistryView struct {
	Registry
	Description string `json:"description,omitempty"`
	// Commit, TrackedBranch and FetchedAt are of the last fetch that worked.
	Commit        string    `json:"commit,omitempty"`
	TrackedBranch string    `json:"trackedBranch,omitempty"`
	FetchedAt     time.Time `json:"fetchedAt,omitzero"`
	// Error is why the last fetch failed, if it did; it is newer than FetchedAt.
	Error    string    `json:"error,omitempty"`
	ErrorAt  time.Time `json:"errorAt,omitzero"`
	Fetching bool      `json:"fetching"`
	Plugins  []Entry   `json:"plugins"`
}

// InstalledView is a plugin installed from a registry, and whether there is
// an update of it.
type InstalledView struct {
	Receipt
	// Local is whether its folder is as it was installed (LocalClean).
	Local    string       `json:"local"`
	LocalWhy string       `json:"localWhy,omitempty"`
	Update   UpdateStatus `json:"update"`
}

// UpdateStatus is what its registry has of an installed plugin.
type UpdateStatus struct {
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	API     int    `json:"api,omitempty"`
	// Commit and Content are what an update would install.
	Commit  string `json:"commit,omitempty"`
	Content string `json:"content,omitempty"`
	Message string `json:"message,omitempty"`
	// CheckedAt is when the registry was fetched last.
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	// Error is why the last look failed: the state is of the one before.
	Error string `json:"error,omitempty"`
}

// status compares an installed plugin with what its registry offers.
func status(rec Receipt, cat *Catalog) UpdateStatus {
	if cat == nil {
		return UpdateStatus{State: UpdateUnknown, Message: "its registry was not fetched yet"}
	}
	s := UpdateStatus{Commit: cat.Commit}
	e := cat.find(rec.Plugin)
	switch {
	case e == nil:
		s.State, s.Message = UpdateMissing, "its registry no longer offers it"
	case e.Content == rec.Content:
		s.State, s.Version, s.API = UpdateCurrent, rec.Version, rec.API
	case e.State == EntryInvalid:
		s.State, s.Message = UpdateInvalid, e.Problem
	default:
		s.Version, s.API, s.Content = e.Version, e.API, e.Content
		switch c := compareSemver(e.Version, rec.Version); {
		case c == 0:
			s.State, s.Message = UpdateUnversioned, fmt.Sprintf("it changed in its registry, still as %s: its publisher must raise the version", e.Version)
		case c < 0:
			s.State, s.Message = UpdateOlder, fmt.Sprintf("its registry has %s, older than the installed %s", e.Version, rec.Version)
		case e.State == EntryIncompatible:
			s.State, s.Message = UpdateIncompatible, e.Problem
		default:
			s.State = UpdateAvailable
		}
	}
	if s.State != UpdateAvailable {
		s.Content = ""
	}
	return s
}

// Snapshot is the registries and the plugins installed of them, as they are
// known: it reads what was fetched, and never the network.
func (r *Registries) Snapshot(ctx context.Context) RegistrySnapshot {
	snap := RegistrySnapshot{Registries: []RegistryView{}, Installed: map[string]InstalledView{}}
	list, err := loadRegistries()
	if err != nil {
		snap.Problem = err.Error()
	}
	r.mu.Lock()
	snap.Checking = r.checking
	failed := map[string]failure{}
	for k, v := range r.failed {
		failed[k] = v
	}
	fetching := map[string]bool{}
	for k := range r.flights {
		fetching[k] = true
	}
	r.mu.Unlock()
	cats := map[string]*Catalog{}
	byID := map[string]Registry{}
	for _, reg := range list {
		byID[reg.ID] = reg
		v := RegistryView{Registry: reg, Plugins: []Entry{}, Fetching: fetching[reg.ID]}
		if cat := r.catalog(ctx, reg); cat != nil {
			cats[reg.ID] = cat
			t, _ := readTip(reg.ID)
			v.Commit, v.TrackedBranch, v.FetchedAt = cat.Commit, t.Branch, t.FetchedAt
			v.Name, v.Description, v.Plugins = cat.Name, cat.Description, cat.Plugins
		}
		if f, ok := failed[reg.ID]; ok {
			v.Error, v.ErrorAt = f.Error, f.At
		}
		snap.Registries = append(snap.Registries, v)
	}
	sort.SliceStable(snap.Registries, func(i, j int) bool { return snap.Registries[i].AddedAt.Before(snap.Registries[j].AddedAt) })
	for id, rec := range readReceipts() {
		v := InstalledView{Receipt: rec}
		v.Local, v.LocalWhy = localState(rec)
		if v.Local == LocalMissing {
			// What is left of a plugin removed by hand: a plugin of that id
			// made later is the user's own.
			r.Manager.prune(id)
			continue
		}
		// The window has no use for each file's digest.
		v.Files = nil
		reg, ok := byID[rec.Registry]
		if !ok || !sameSource(rec, reg) {
			v.Update = UpdateStatus{State: UpdateRemoved, Message: fmt.Sprintf("it came from %s (%s), which is not one of your registries", rec.RegistryName, rec.URL)}
		} else {
			v.Update = status(rec, cats[reg.ID])
			if t, ok := readTip(reg.ID); ok {
				v.Update.CheckedAt = t.FetchedAt
			}
			if f, ok := failed[reg.ID]; ok {
				v.Update.Error = f.Error
			}
		}
		snap.Installed[id] = v
	}
	return snap
}

// Publish sends the snapshot to Changed.
func (r *Registries) Publish() {
	if r.Changed == nil {
		return
	}
	// One at a time, so that the last one sent is of the last state.
	r.published.Lock()
	defer r.published.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), gitReadTimeout)
	defer cancel()
	r.Changed(r.Snapshot(ctx))
}

// Check looks for updates once: each registry that an installed plugin came
// from is fetched once, and all of them at the same time.
func (r *Registries) Check(ctx context.Context) {
	r.mu.Lock()
	if r.checking {
		r.mu.Unlock()
		return
	}
	r.checking = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.checking = false
		r.mu.Unlock()
		r.Publish()
	}()
	r.Publish()
	list, err := loadRegistries()
	if err != nil {
		r.logf("gui: registries: %v", err)
		return
	}
	used := map[string]bool{}
	for _, rec := range readReceipts() {
		used[rec.Registry] = true
	}
	var wg sync.WaitGroup
	for _, reg := range list {
		if !used[reg.ID] {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.fetch(ctx, reg); err != nil && ctx.Err() == nil {
				r.logf("gui: registry %s: %v", reg.URL, err)
			}
		}()
	}
	wg.Wait()
}

// Kick asks for a look for updates now. One under way is that look.
func (r *Registries) Kick() {
	r.mu.Lock()
	if r.kicks == nil {
		r.kicks = make(chan struct{}, 1)
	}
	busy, kicks := r.checking, r.kicks
	r.mu.Unlock()
	if busy {
		return
	}
	select {
	case kicks <- struct{}{}:
	default:
	}
}

// Run looks for updates until ctx ends.
func (r *Registries) Run(ctx context.Context) {
	r.mu.Lock()
	if r.kicks == nil {
		r.kicks = make(chan struct{}, 1)
	}
	kicks := r.kicks
	r.mu.Unlock()
	t := time.NewTicker(CheckInterval)
	defer t.Stop()
	for {
		r.Check(ctx)
		t.Reset(CheckInterval)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kicks:
		}
	}
}
