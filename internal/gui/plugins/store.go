package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

// maxStored bounds what one plugin keeps.
const maxStored = 8 << 20

// Store keeps what plugins remember, one file for each. Unlike a plugin's
// folder, changing it builds nothing.
type Store struct{ mu sync.Mutex }

func storePath(id string) string { return filepath.Join(Dir(), ".data", id+".json") }

// All is everything a plugin keeps.
func (s *Store) All(id string) (map[string]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(id)
}

func (s *Store) load(id string) (map[string]json.RawMessage, error) {
	if err := ValidID(id); err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	raw, err := os.ReadFile(storePath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", storePath(id), err)
	}
	return out, nil
}

// Set keeps a value; null forgets it.
func (s *Store) Set(id, key string, value json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load(id)
	if err != nil {
		return err
	}
	if len(value) == 0 || string(value) == "null" {
		delete(all, key)
	} else {
		all[key] = value
	}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if len(raw) > maxStored {
		return fmt.Errorf("plugin %s keeps too much: %d MB at most", id, maxStored>>20)
	}
	if err := os.MkdirAll(filepath.Dir(storePath(id)), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(storePath(id), raw, 0o600)
}
