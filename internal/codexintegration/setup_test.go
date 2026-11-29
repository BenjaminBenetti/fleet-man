package codexintegration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallPreservesAdminConfigAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	hooks := filepath.Join(dir, "hooks.json")
	target := filepath.Join(dir, "admin.toml")
	config := filepath.Join(dir, "config.toml")
	original := []byte("# site settings\n[profiles.dev]\nmodel = 'example'\n")
	if err := os.WriteFile(target, original, 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooks, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"audit"}]}]}}`), 0640); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir, true); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(hooks)
	if err != nil {
		t.Fatal(err)
	}
	var registered struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal(first, &registered); err != nil {
		t.Fatal(err)
	}
	if registered.Hooks["Stop"][0].Hooks[0].Command != "audit" {
		t.Fatal("lost existing hook")
	}
	for _, event := range lifecycleEvents {
		groups := registered.Hooks[event]
		if groups[len(groups)-1].Hooks[0].Command != hookCommand {
			t.Fatalf("no Fleet hook for %s", event)
		}
	}
	next, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(next, original) || !bytes.Contains(next, []byte("[mcp_servers.fleet_status]")) {
		t.Fatalf("config: %s", next)
	}
	if link, err := os.Readlink(config); err != nil || link != target {
		t.Fatalf("lost symlink %q: %v", link, err)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0640 {
		t.Fatal(info.Mode())
	}
	if err := Install(dir, true); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(hooks)
	if !bytes.Equal(first, again) || strings.Count(string(again), hookCommand) != len(lifecycleEvents) {
		t.Fatal("duplicate or changed hooks")
	}
	after, _ := os.Stat(target)
	if !os.SameFile(info, after) {
		t.Fatal("unchanged config was rewritten")
	}
}

func TestInstallPreservesInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	original := []byte("[invalid")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir, true); err == nil {
		t.Fatal("accepted broken TOML")
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, original) {
		t.Fatal("overwrote invalid config", err)
	}
}
