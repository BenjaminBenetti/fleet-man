// Package admiralskill installs the Fleet Admiral skill for Claude Code and
// for Yap Man, when present, on client startup.
//
// SKILL.md teaches agents to spin up instances and delegate work through the
// MCP tools registered by internal/admiralmcp. It refers to PLUGINS.md, the
// guide to writing panes for the desktop GUI. Both ship in the fleet binary.
//
// Installation is hash-gated to keep startup cheap: a .hash file alongside the
// installed files records the sha256 of the content that was written. On each
// startup we compare the embedded content's hash to that file and check for
// missing files before deciding to rewrite.
package admiralskill

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/yapman"
)

// ===========================================
// Constants
// ===========================================

// skillName is both the skill's frontmatter name and its install directory
// basename under each agent's skills directory.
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

// EnsureInstalled refreshes ~/.claude/skills and, when Yap Man is detected,
// ~/yap/skills. A failure in one directory never prevents the other install.
//
// It is best-effort: any failure is returned, never propagated as a fatal
// startup error — a skill-install hiccup must never stop `fleet` from running.
// This package is client-side (it runs on client startup), so it deliberately
// does not log via the server-owned event log; it just returns the error and
// lets the caller decide. The startup caller swallows it.
func EnsureInstalled() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	err = install(filepath.Join(home, ".claude", "skills"), 0o755)
	if dirs, ok := yapman.Detect(home); ok {
		err = errors.Join(err, install(dirs.Skills, 0o750))
	}
	return err
}

// InstalledIn reports whether the current skill is installed under skills.
// The marker can outlive a file removed between launches.
func InstalledIn(skills string) bool {
	dir := filepath.Join(skills, skillName)
	if got, err := os.ReadFile(filepath.Join(dir, hashFile)); err != nil || string(got) != skillHash() {
		return false
	}
	for _, f := range Files() {
		info, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

func install(skills string, mode os.FileMode) error {
	if InstalledIn(skills) {
		return nil
	}

	dir := filepath.Join(skills, skillName)
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}

	// Write the skill first, then the hash. If the process dies between the two,
	// the hash is absent/stale and we simply rewrite next startup — the skill
	// is never recorded as current until it is actually on disk.
	for _, f := range Files() {
		if err := atomicfile.Write(filepath.Join(dir, f.Name), f.Content, 0o644); err != nil {
			return err
		}
	}
	return atomicfile.Write(filepath.Join(dir, hashFile), []byte(skillHash()), 0o644)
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

// The embedded files are the same for every installation and status check.
var skillHash = sync.OnceValue(func() string {
	hash := sha256.New()
	for _, f := range Files() {
		hash.Write(f.Content)
	}
	return hex.EncodeToString(hash.Sum(nil))
})
