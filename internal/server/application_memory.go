package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Never interpret a helper-provided path on the daemon host. Host and
// instance history travel back only to the source which produced them.
type applicationMemory struct {
	Created time.Time
	History json.RawMessage
}

func (s *applicationSource) memoryPath() string {
	name := "instance.json"
	if s.host {
		name = "siblings.json"
	}
	return filepath.Join(state.ApplicationDir(s.w.key.fleet, s.w.key.instance), name)
}

func (s *applicationSource) load() []byte {
	s.w.hub.memoryMu.Lock()
	defer s.w.hub.memoryMu.Unlock()
	var m applicationMemory
	data, err := os.ReadFile(s.memoryPath())
	if err != nil || json.Unmarshal(data, &m) != nil || !m.Created.Equal(s.w.inst.CreatedAt) || len(m.History) > appview.MaxHistory {
		return nil
	}
	return m.History
}

func (s *applicationSource) save(history json.RawMessage) {
	if len(history) > appview.MaxHistory {
		return
	}
	data, err := json.Marshal(applicationMemory{Created: s.w.inst.CreatedAt, History: history})
	if err != nil {
		return
	}
	path := s.memoryPath()
	s.w.hub.memoryMu.Lock()
	defer s.w.hub.memoryMu.Unlock()
	if s.ctx.Err() == nil && os.MkdirAll(filepath.Dir(path), 0700) == nil {
		_ = atomicfile.Write(path, data, 0600)
	}
}

func (h *applicationHub) destroy(fleetName, instance string) {
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	h.mu.Lock()
	key := applicationKey{fleetName, instance}
	delete(h.pending, key)
	delete(h.histories, key)
	if w := h.watches[key]; w != nil {
		w.stopLocked()
	}
	h.mu.Unlock()

	// A write which already started must finish before removal. Later
	// writes will see the cancelled watch under this same lock.
	h.memoryMu.Lock()
	defer h.memoryMu.Unlock()
	dir := state.ApplicationDir(fleetName, instance)
	_ = os.Remove(filepath.Join(dir, "instance.json"))
	_ = os.Remove(filepath.Join(dir, "siblings.json"))
	_ = os.Remove(filepath.Join(dir, "collection.json"))
	_ = os.Remove(filepath.Join(dir, "corrections.json"))
	_ = os.Remove(dir)
}
