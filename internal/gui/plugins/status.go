package plugins

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

// Status is how a plugin is doing, kept in a file for who writes it: the last
// build, and what the GUI's window made of it.
type Status struct {
	ID     string  `json:"id"`
	Build  Built   `json:"build"`
	Window *Window `json:"window,omitempty"`
	// Runtime are the latest errors of the bundle the window has loaded.
	Runtime []RuntimeError `json:"runtime,omitempty"`
}

// Built is a build's outcome.
type Built struct {
	At time.Time `json:"at"`
	OK bool      `json:"ok"`
	// Hash names the bundle, of a build that worked.
	Hash string `json:"hash,omitempty"`
	Problems
}

// Window is what became of a bundle in the GUI's window.
type Window struct {
	At   time.Time `json:"at"`
	Hash string    `json:"hash"`
	// State is "loaded", "failed" or "off".
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	Stack   string `json:"stack,omitempty"`
}

// RuntimeError is one that a plugin's code threw.
type RuntimeError struct {
	At time.Time `json:"at"`
	// Where it was thrown: a pane's id, or "" outside of one.
	Pane    string `json:"pane,omitempty"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
}

const maxRuntimeErrors = 10

func statusDir() string { return filepath.Join(Dir(), ".status") }

func statusPath(id string) string { return filepath.Join(statusDir(), id+".json") }

// ReadStatus is the plugin's last status; a GUI wrote it, so it may be old.
func ReadStatus(id string) (Status, error) {
	s := Status{ID: id}
	if err := ValidID(id); err != nil {
		return s, err
	}
	raw, err := os.ReadFile(statusPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

func (s Status) write() error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(statusDir(), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(statusPath(s.ID), append(raw, '\n'), 0o644)
}
