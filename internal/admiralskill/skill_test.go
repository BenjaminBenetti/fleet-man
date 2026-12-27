package admiralskill

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withHome points HOME (and USERPROFILE on Windows) at a temp dir so
// EnsureInstalled writes into an isolated ~/.claude and never touches the real
// user home.
func withHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")
	return home
}

// TestEnsureInstalledWritesSkillAndHash verifies a clean install writes the
// embedded SKILL.md and a matching .hash into ~/.claude/skills/fleet-admiral.
func TestEnsureInstalledWritesSkillAndHash(t *testing.T) {
	home := withHome(t)

	if err := EnsureInstalled(); err != nil {
		t.Fatalf("EnsureInstalled() = %v, want nil", err)
	}

	dir := filepath.Join(home, ".claude", "skills", skillName)

	got, err := os.ReadFile(filepath.Join(dir, skillFile))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if string(got) != string(skillContent) {
		t.Errorf("installed SKILL.md does not match embedded content")
	}

	hash, err := os.ReadFile(filepath.Join(dir, hashFile))
	if err != nil {
		t.Fatalf("read hash: %v", err)
	}
	if string(hash) != installedHash() {
		t.Errorf("hash file = %q, want %q", hash, installedHash())
	}
	if _, err := os.Stat(filepath.Join(home, "yap")); !errors.Is(err, os.ErrNotExist) {
		t.Error("created ~/yap without Yap Man")
	}
}

func TestEnsureInstalledYapMan(t *testing.T) {
	home := withHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".local", "share", "yap-man", "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(home, "yap", "skills")
	dir := filepath.Join(skills, Name)
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	for _, f := range Files() {
		got, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil || !bytes.Equal(got, f.Content) {
			t.Fatalf("installed %s differs from the embedded copy, error %v", f.Name, err)
		}
	}
	marker := filepath.Join(dir, hashFile)
	if got, err := os.ReadFile(marker); err != nil || string(got) != installedHash() {
		t.Fatalf("Yap Man skill hash = %q, %v", got, err)
	}

	manifest := filepath.Join(dir, skillFile)
	old := time.Unix(12345, 0)
	if err := os.Chtimes(manifest, old, old); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(manifest); err != nil || !info.ModTime().Equal(old) {
		t.Error("rewrote the unchanged Yap Man skill")
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if InstalledIn(skills) {
		t.Fatal("missing SKILL.md treated as installed")
	}
	if err := EnsureInstalled(); err != nil || !InstalledIn(skills) {
		t.Fatalf("did not restore missing SKILL.md: %v", err)
	}
}

func TestYapManSkillIndependentOfClaude(t *testing.T) {
	home := withHome(t)
	if err := os.MkdirAll(filepath.Join(home, "yap", "mcp"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInstalled(); err == nil {
		t.Error("expected the Claude install to fail")
	}
	if !InstalledIn(filepath.Join(home, "yap", "skills")) {
		t.Error("Claude error prevented Yap Man skill install")
	}
}

// TestEnsureInstalledIsIdempotent verifies the fast path: when the hash already
// matches, EnsureInstalled does not rewrite SKILL.md.
func TestEnsureInstalledIsIdempotent(t *testing.T) {
	home := withHome(t)

	if err := EnsureInstalled(); err != nil {
		t.Fatalf("first EnsureInstalled() = %v", err)
	}

	skillPath := filepath.Join(home, ".claude", "skills", skillName, skillFile)
	info, err := os.Stat(skillPath)
	if err != nil {
		t.Fatalf("stat SKILL.md: %v", err)
	}

	if err := EnsureInstalled(); err != nil {
		t.Fatalf("second EnsureInstalled() = %v", err)
	}

	info2, err := os.Stat(skillPath)
	if err != nil {
		t.Fatalf("stat SKILL.md after second run: %v", err)
	}
	if !info2.ModTime().Equal(info.ModTime()) {
		t.Errorf("SKILL.md was rewritten on the no-op path (mtime changed)")
	}
}

// TestEnsureInstalledRewritesOnHashMismatch verifies a stale hash forces a
// rewrite of SKILL.md back to the embedded content.
func TestEnsureInstalledRewritesOnHashMismatch(t *testing.T) {
	home := withHome(t)
	dir := filepath.Join(home, ".claude", "skills", skillName)

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Pre-seed a stale install: wrong content + a non-matching hash.
	if err := os.WriteFile(filepath.Join(dir, skillFile), []byte("stale"), 0o644); err != nil {
		t.Fatalf("seed SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, hashFile), []byte("deadbeef"), 0o644); err != nil {
		t.Fatalf("seed hash: %v", err)
	}

	if err := EnsureInstalled(); err != nil {
		t.Fatalf("EnsureInstalled() = %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, skillFile))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if string(got) != string(skillContent) {
		t.Errorf("SKILL.md was not refreshed to embedded content on hash mismatch")
	}
	hash, _ := os.ReadFile(filepath.Join(dir, hashFile))
	if string(hash) != installedHash() {
		t.Errorf("hash not updated after rewrite")
	}
}

// installedHash is what EnsureInstalled records.
func installedHash() string {
	var all []byte
	for _, f := range Files() {
		all = append(all, f.Content...)
	}
	sum := sha256.Sum256(all)
	return hex.EncodeToString(sum[:])
}

// The guide to GUI plugins is installed beside SKILL.md, which names it.
func TestEnsureInstalledWritesPluginGuide(t *testing.T) {
	home := withHome(t)
	if err := EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, ".claude", "skills", skillName, pluginGuideFile))
	if err != nil || string(got) != string(PluginGuide()) {
		t.Fatalf("installed %s: %v", pluginGuideFile, err)
	}
	if !strings.Contains(string(Content()), pluginGuideFile) {
		t.Errorf("SKILL.md does not mention %s", pluginGuideFile)
	}
}
