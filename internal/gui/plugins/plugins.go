// Package plugins is what the desktop GUI knows of the user's own panes: where
// they are on this machine, how one is described, and how its source becomes
// something the GUI's window can load.
//
// A plugin is a folder of ~/.fleet/plugins: a plugin.json and the TypeScript it
// names. Nothing is installed and nothing is built ahead: fleet bundles the
// source itself and the GUI loads it as a part of its own window, with its React
// and its components (guide: internal/admiralskill/PLUGINS.md).
//
// BOUNDARY: client code, like the rest of internal/gui (depguard, .golangci.yml).
package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
)

// APIVersion is the version of the module a plugin imports as "fleet". A plugin
// that names a newer one is not loaded.
const APIVersion = 1

// ManifestName is the file that makes a folder a plugin.
const ManifestName = "plugin.json"

// Dir is where the user's plugins are.
func Dir() string { return filepath.Join(fleetpaths.Dir(), "plugins") }

// buildDir is where the GUI's window loads the bundles from.
func buildDir() string { return filepath.Join(fleetpaths.Dir(), "gui", "plugins") }

var idPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$`)

// ValidID says why id cannot name a plugin or a pane.
func ValidID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("invalid id %q: use lowercase letters, digits and dashes, 48 at most", id)
	}
	return nil
}

// Manifest is a plugin.json.
type Manifest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Author      string `json:"author,omitempty"`
	// Icon is the name of a Lucide icon ("git-branch").
	Icon string `json:"icon,omitempty"`
	// API is the version of the "fleet" module it was written for.
	API int `json:"api,omitempty"`
	// Main is the source to start from, index.tsx unless given.
	Main string `json:"main,omitempty"`
	// Panes are those it adds; without any, one that Main exports as default.
	Panes []Pane `json:"panes,omitempty"`
	// Submenu lists its panes under one row of a menu, with its name and icon.
	Submenu bool `json:"submenu,omitempty"`
}

// Pane is one kind of panel that a plugin adds.
type Pane struct {
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Of is what there is one of it for: the "app" (the usual), each "fleet" or
	// each "instance".
	Of string `json:"of,omitempty"`
	// Place is where it opens: "main" (the usual), "left", "right" or "below".
	Place string `json:"place,omitempty"`
	// Width and Height are its size beside the main area.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Export is what Main exports it as, "default" unless given.
	Export string `json:"export,omitempty"`
	// Keep keeps it mounted while another tab covers it.
	Keep bool `json:"keep,omitempty"`
}

// Problem is something wrong with a plugin, and where.
type Problem struct {
	Text string `json:"text"`
	File string `json:"file,omitempty"`
	// Line counts from 1, Column from 0.
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	LineText string `json:"lineText,omitempty"`
}

func (p Problem) String() string {
	var b strings.Builder
	if p.File != "" {
		fmt.Fprintf(&b, "%s:%d:%d: ", p.File, p.Line, p.Column+1)
	}
	b.WriteString(p.Text)
	if p.LineText != "" {
		fmt.Fprintf(&b, "\n    %s\n    %s^", p.LineText, strings.Repeat(" ", min(p.Column, len(p.LineText))))
	}
	return b.String()
}

// Plugin is one plugin, as it is on disk.
type Plugin struct {
	ID  string `json:"id"`
	Dir string `json:"dir"`
	Manifest
	// Errors keep it from being built, Warnings do not.
	Errors   []Problem `json:"errors"`
	Warnings []Problem `json:"warnings"`
}

// Scan lists the plugins, by id. Folders whose name starts with a dot are not
// plugins, nor are those without a plugin.json.
func Scan() ([]Plugin, error) {
	entries, err := os.ReadDir(Dir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Plugin
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(Dir(), e.Name())
		// Stat, so that a link to a folder elsewhere is one as well.
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
			continue
		}
		out = append(out, Read(e.Name()))
	}
	return out, nil
}

// Find reads the plugin called id.
func Find(id string) (Plugin, error) {
	if err := ValidID(id); err != nil {
		return Plugin{}, err
	}
	if _, err := os.Stat(filepath.Join(Dir(), id, ManifestName)); err != nil {
		return Plugin{}, fmt.Errorf("no plugin %q: %s is missing", id, filepath.Join(Dir(), id, ManifestName))
	}
	return Read(id), nil
}

// Read reads a plugin's manifest; what is wrong with it is in the result.
func Read(id string) Plugin {
	dir := filepath.Join(Dir(), id)
	raw, err := os.ReadFile(filepath.Join(dir, ManifestName))
	p := parse(id, raw, err)
	p.Dir = dir
	return p
}

// parse makes a plugin of its manifest, or of why that cannot be read.
func parse(id string, raw []byte, err error) Plugin {
	p := Plugin{ID: id, Errors: []Problem{}, Warnings: []Problem{}}
	fail := func(format string, args ...any) {
		p.Errors = append(p.Errors, Problem{File: ManifestName, Line: 1, Text: fmt.Sprintf(format, args...)})
	}
	if err := ValidID(id); err != nil {
		fail("the folder names the plugin: %v", err)
	}
	if err != nil {
		fail("%v", err)
	} else if err := json.Unmarshal(raw, &p.Manifest); err != nil {
		p.Errors = append(p.Errors, jsonProblem(raw, err))
	} else {
		strict := json.NewDecoder(bytes.NewReader(raw))
		strict.DisallowUnknownFields()
		if err := strict.Decode(&Manifest{}); err != nil {
			p.Warnings = append(p.Warnings, Problem{File: ManifestName, Line: 1, Text: strings.TrimPrefix(err.Error(), "json: ")})
		}
	}
	m := &p.Manifest
	if m.Name == "" {
		m.Name = id
	}
	if m.Main == "" {
		m.Main = "index.tsx"
	}
	if m.API == 0 {
		m.API = APIVersion
	}
	if m.API > APIVersion {
		fail("%s", apiProblem(m.API))
	}
	if !filepath.IsLocal(filepath.FromSlash(m.Main)) {
		fail("main %q is outside the plugin's folder", m.Main)
	}
	if len(m.Panes) == 0 {
		m.Panes = []Pane{{ID: "main", Title: m.Name, Description: m.Description}}
	}
	seen := map[string]bool{}
	for i := range m.Panes {
		x := &m.Panes[i]
		if err := ValidID(x.ID); err != nil {
			fail("pane %d: %v", i+1, err)
		} else if seen[x.ID] {
			fail("two panes have the id %q", x.ID)
		}
		seen[x.ID] = true
		if x.Title == "" {
			x.Title = x.ID
			if len(m.Panes) == 1 {
				x.Title = m.Name
			}
		}
		if x.Icon == "" {
			x.Icon = m.Icon
		}
		if x.Export == "" {
			x.Export = "default"
		}
		oneOf := func(field string, v *string, usual string, others ...string) {
			if *v == "" {
				*v = usual
			}
			if *v != usual && !slices.Contains(others, *v) {
				fail("pane %q: %s is %q, not one of %s", x.ID, field, *v, strings.Join(append([]string{usual}, others...), ", "))
			}
		}
		oneOf("of", &x.Of, "app", "fleet", "instance")
		oneOf("place", &x.Place, "main", "left", "right", "below")
	}
	return p
}

// apiProblem is what is wrong with a plugin for a newer API.
func apiProblem(api int) string {
	return fmt.Sprintf("it needs version %d of the plugin API; this fleet has %d", api, APIVersion)
}

// jsonProblem places a JSON error in its file.
func jsonProblem(raw []byte, err error) Problem {
	p := Problem{File: ManifestName, Line: 1, Text: err.Error()}
	var offset int64
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		offset = syntax.Offset
	case errors.As(err, &kind):
		offset = kind.Offset
	default:
		return p
	}
	before := raw[:min(max(offset-1, 0), int64(len(raw)))]
	p.Line = bytes.Count(before, []byte("\n")) + 1
	p.Column = len(before) - (bytes.LastIndexByte(before, '\n') + 1)
	if line, _, _ := bytes.Cut(raw[len(before)-p.Column:], []byte("\n")); len(line) < 300 {
		p.LineText = string(line)
	}
	return p
}

// Remove takes a plugin away. It may be the user's only copy, so it moves to
// the trash folder; of a link to a folder elsewhere only the link goes. It
// returns where the plugin went, or "" of a link.
func Remove(id string) (string, error) {
	if err := ValidID(id); err != nil {
		return "", err
	}
	dir := filepath.Join(Dir(), id)
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	_ = os.Remove(statusPath(id))
	_ = os.RemoveAll(filepath.Join(buildDir(), id))
	forget(id)
	if st.Mode()&fs.ModeSymlink != 0 {
		return "", os.Remove(dir)
	}
	return toTrash(id)
}

// toTrash moves a plugin's folder to the trash; of a link, only the link. The
// trash is the GUI's own folder: one that is a link, or not a folder, takes
// nothing.
func toTrash(id string) (string, error) {
	trash := filepath.Join(Dir(), ".trash")
	if err := os.Mkdir(trash, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if st, err := os.Lstat(trash); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder (a link?): nothing was moved to it", trash)
	}
	to := filepath.Join(trash, id+"-"+time.Now().Format("20060102-150405.000"))
	return to, os.Rename(filepath.Join(Dir(), id), to)
}
