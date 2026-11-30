package bridge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
)

// prefs is the GUI's own state on this machine: its theme, its dock layouts,
// its terminal settings. The daemon knows nothing of it.
type prefs struct {
	b  *Bridge
	mu sync.Mutex
}

func newPrefs(b *Bridge) *prefs { return &prefs{b: b} }

func prefsPath() string { return filepath.Join(fleetpaths.Dir(), "gui", "prefs.json") }

func (p *prefs) load() (map[string]json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loadLocked()
}

func (p *prefs) loadLocked() (map[string]json.RawMessage, error) {
	raw, err := os.ReadFile(prefsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &out); err != nil {
		p.b.logf("gui: %s: %v (starting from defaults)", prefsPath(), err)
		return map[string]json.RawMessage{}, nil
	}
	return out, nil
}

// set writes the named preferences; a null value removes one.
func (p *prefs) set(values map[string]json.RawMessage) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, err := p.loadLocked()
	if err != nil {
		return err
	}
	for k, v := range values {
		if string(v) == "null" {
			delete(cur, k)
			continue
		}
		cur[k] = v
	}
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(prefsPath()), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(prefsPath(), raw, 0o600)
}
