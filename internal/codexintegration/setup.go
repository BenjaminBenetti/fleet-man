// Package codexintegration provides Fleet's instance-local Codex configuration.
package codexintegration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/pelletier/go-toml/v2"
)

// Codex treats hooks in the system layer as managed and loads them regardless
// of the user's CODEX_HOME. Only the staged Fleet executable is registered.
const hookCommand = "/usr/bin/fleet codex-hook"

var lifecycleEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "Stop", "Interrupt", "SessionEnd"}

// Install sets up the system layer in a Fleet instance. Serialize simultaneous
// starts, keep administrator entries and permissions, and retain config symlinks.
func Install(dir string, footer bool) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// A shared CODEX_HOME may live on NFS, whose exclusive flock needs a
	// writable file descriptor. Use the same stable lock as the CLI installer.
	lock, err := os.OpenFile(filepath.Join(dir, ".fleet-codex.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if err := update(filepath.Join(dir, "hooks.json"), addHooks); err != nil {
		return err
	}
	if footer {
		return update(filepath.Join(dir, "config.toml"), addFooter)
	}
	return nil
}

func update(path string, merge func([]byte) ([]byte, error)) error {
	mode := os.FileMode(0644)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			path, err = filepath.EvalSymlinks(path)
			if err != nil {
				return err
			}
			info, err = os.Stat(path)
			if err != nil {
				return err
			}
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next, err := merge(old)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if bytes.Equal(old, next) {
		return nil
	}
	return atomicfile.Write(path, next, mode)
}

func addHooks(old []byte) ([]byte, error) {
	doc := map[string]json.RawMessage{}
	if len(old) > 0 {
		if err := json.Unmarshal(old, &doc); err != nil {
			return nil, err
		}
		if doc == nil {
			return nil, errors.New("expected a hooks document")
		}
	}
	events := map[string][]json.RawMessage{}
	if raw, ok := doc["hooks"]; ok {
		if err := json.Unmarshal(raw, &events); err != nil {
			return nil, err
		}
		if events == nil {
			return nil, errors.New("expected a hooks object")
		}
	}
	group := json.RawMessage(`{"hooks":[{"type":"command","command":"` + hookCommand + `"}]}`)
	changed := false
	for _, event := range lifecycleEvents {
		found := false
		for _, entry := range events[event] {
			var g struct {
				Hooks []struct{ Type, Command string }
			}
			if err := json.Unmarshal(entry, &g); err != nil {
				return nil, err
			}
			for _, h := range g.Hooks {
				if h.Type == "command" && h.Command == hookCommand {
					found = true
				}
			}
		}
		if !found {
			events[event] = append(events[event], group)
			changed = true
		}
	}
	if !changed {
		return old, nil
	}
	raw, err := json.Marshal(events)
	if err != nil {
		return nil, err
	}
	doc["hooks"] = raw
	return json.MarshalIndent(doc, "", "  ")
}

func addFooter(old []byte) ([]byte, error) {
	var cfg struct {
		Servers map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(old, &cfg); err != nil {
		return nil, err
	}
	if _, exists := cfg.Servers["fleet_status"]; exists {
		return old, nil
	}
	next := append(bytes.Clone(old), []byte(`
[mcp_servers.fleet_status]
command = "/usr/bin/fleet"
args = ["codex-footer"]
`)...)
	// An inline table is sealed in TOML. Leave such an administrator config
	// intact and report the conflict instead of installing an unreadable file.
	return next, toml.Unmarshal(next, &cfg)
}
