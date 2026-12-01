// Package admiralskill installs the "Fleet Admiral" Claude Code skill into the
// user's personal skills directory (~/.claude/skills/fleet-admiral) on client
// startup.
//
// Its SKILL.md teaches a coding agent to act as an orchestrator: spinning up
// fleet instances and delegating work to the agents inside them via fleet's MCP
// tools (registered in Claude Code by the companion package
// internal/admiralmcp). Beside it, PLUGINS.md is the guide to writing panes for
// the desktop GUI, which SKILL.md refers to: an agent reads it only when that is
// what it is asked for. They are embedded into the fleet binary at build time
// (//go:embed) so deployment is just the binary — there is no separate asset to
// ship.
//
// Installation is hash-gated to keep startup cheap: a .hash file alongside the
// installed files records the sha256 of the content that was written. On each
// startup we compare the embedded content's hash to that file and only rewrite
// when they differ (a fresh install, or a fleet upgrade that changed the skill).
// The common case — already installed, unchanged — costs one small file read.
package admiralskill

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"os"
	"path/filepath"
)

// ===========================================
// Constants
// ===========================================

// skillName is both the skill's frontmatter name and its install directory
// basename under ~/.claude/skills.
const skillName = "fleet-admiral"

// skillFile is the canonical Claude Code skill manifest filename.
const skillFile = "SKILL.md"

// pluginGuideFile is the guide to GUI plugins, beside it.
const pluginGuideFile = "PLUGINS.md"

// hashFile records the sha256 of the files last written here. It lives inside
// the skill folder (dotfile so it doesn't read as skill content) and is the
// fast-path gate that lets startup skip a rewrite when nothing changed.
const hashFile = ".hash"

// ===========================================
// Embedded content
// ===========================================

// skillContent is the SKILL.md packed into the binary at build time.
//
//go:embed SKILL.md
var skillContent []byte

// pluginGuide is the PLUGINS.md packed into the binary at build time.
//
//go:embed PLUGINS.md
var pluginGuide []byte

// ===========================================
// Public API
// ===========================================

// EnsureInstalled writes the Fleet Admiral skill into ~/.claude/skills if it is
// missing or out of date, and is a cheap no-op otherwise.
//
// It is best-effort: any failure is returned, never propagated as a fatal
// startup error — a skill-install hiccup must never stop `fleet` from running.
// This package is client-side (it runs on client startup), so it deliberately
// does not log via the server-owned event log; it just returns the error and
// lets the caller decide. The startup caller swallows it.
func EnsureInstalled() error {
	dir, err := skillDir()
	if err != nil {
		return err
	}

	var all []byte
	for _, f := range Files() {
		all = append(all, f.Content...)
	}
	want := contentHash(all)

	// Fast path: already installed with the exact content we'd write.
	if got, err := os.ReadFile(filepath.Join(dir, hashFile)); err == nil && string(got) == want {
		return nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	// Write the skill first, then the hash. If the process dies between the two,
	// the hash is absent/stale and we simply rewrite next startup — the skill
	// is never recorded as current until it is actually on disk.
	for _, f := range Files() {
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Content, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, hashFile), []byte(want), 0o644)
}

// Name is the skill's name (its frontmatter name and directory basename).
const Name = skillName

// Content returns the skill's SKILL.md. Callers must not modify it.
func Content() []byte {
	return skillContent
}

// File is one file of the skill's directory.
type File struct {
	Name    string
	Content []byte
}

// Files returns the skill's files, SKILL.md first. Callers must not modify
// their content.
func Files() []File {
	return []File{{skillFile, skillContent}, {pluginGuideFile, pluginGuide}}
}

// PluginGuide returns the guide to writing GUI plugins. Callers must not modify
// it.
func PluginGuide() []byte {
	return pluginGuide
}

// ===========================================
// Internal helpers
// ===========================================

// skillDir is ~/.claude/skills/fleet-admiral, the personal-skills location
// Claude Code loads on startup.
func skillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "skills", skillName), nil
}

// contentHash returns the hex sha256 of b, used as the .hash file contents.
func contentHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
