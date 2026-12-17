package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// home isolates ~/.fleet and returns the plugins folder.
func home(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return Dir()
}

// put writes a plugin's files.
func put(t *testing.T, id string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(Dir(), id, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

var testExports = Exports{
	"fleet":             {"Button", "useActiveInstance"},
	"fleet/ui/basic":    {"Button", "Card"},
	"react":             {"default", "useState"},
	"react/jsx-runtime": {"Fragment", "jsx", "jsxs"},
}

func texts(list []Problem) string {
	var out []string
	for _, p := range list {
		out = append(out, p.String())
	}
	return strings.Join(out, "\n")
}

func TestScan(t *testing.T) {
	dir := home(t)
	if got, err := Scan(); err != nil || got != nil {
		t.Fatalf("without a folder: %v, %v", got, err)
	}
	put(t, "clock", map[string]string{"plugin.json": `{"name": "Clock"}`})
	put(t, "not-one", map[string]string{"index.tsx": ""})
	put(t, ".hidden", map[string]string{"plugin.json": `{}`})
	put(t, "Bad_Name", map[string]string{"plugin.json": `{}`})
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "plugin.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	got, err := Scan()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range got {
		ids = append(ids, p.ID)
		if bad := p.ID == "Bad_Name"; bad != (len(p.Errors) > 0) {
			t.Errorf("%s: errors %s", p.ID, texts(p.Errors))
		}
	}
	if want := "Bad_Name clock linked"; strings.Join(ids, " ") != want {
		t.Errorf("plugins %v, want %s", ids, want)
	}
	clock, err := Find("clock")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Pane{ID: "main", Title: "Clock", Of: "app", Place: "main", Export: "default"}); len(clock.Panes) != 1 || clock.Panes[0] != want {
		t.Errorf("panes %+v, want %+v", clock.Panes, want)
	}
	for _, id := range []string{"../clock", "", "none"} {
		if _, err := Find(id); err == nil {
			t.Errorf("found %q", id)
		}
	}
}

func TestManifestProblems(t *testing.T) {
	home(t)
	for _, tc := range []struct{ name, manifest, want string }{
		{"syntax", "{\n  \"name\": \"x\",,\n}", `plugin.json:2:15: invalid character ','`},
		{"type", "{\n  \"panes\": 3\n}", "plugin.json:2:"},
		{"api", `{"api": 99}`, "needs version 99 of the plugin API"},
		{"main", `{"main": "../../etc/passwd"}`, "outside the plugin's folder"},
		{"of", `{"panes": [{"id": "a", "of": "planet"}]}`, `of is "planet", not one of app, fleet, instance`},
		{"place", `{"panes": [{"id": "a", "place": "top"}]}`, `place is "top"`},
		{"pane id", `{"panes": [{"id": "A b"}]}`, "pane 1: invalid id"},
		{"twice", `{"panes": [{"id": "a"}, {"id": "a"}]}`, `two panes have the id "a"`},
		{"submenu", "{\n  \"submenu\": \"yes\"\n}", "plugin.json:2:"},
	} {
		put(t, "p", map[string]string{"plugin.json": tc.manifest})
		if got := texts(Read("p").Errors); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	put(t, "p", map[string]string{"plugin.json": `{"nmae": "x"}`})
	if p := Read("p"); len(p.Errors) != 0 || !strings.Contains(texts(p.Warnings), `unknown field "nmae"`) {
		t.Errorf("unknown field: %s / %s", texts(p.Errors), texts(p.Warnings))
	}
}

func TestManifestSubmenu(t *testing.T) {
	home(t)
	for manifest, want := range map[string]bool{`{"submenu": true}`: true, `{"submenu": false}`: false, `{}`: false} {
		put(t, "p", map[string]string{"plugin.json": manifest})
		p := Read("p")
		if p.Submenu != want || len(p.Errors)+len(p.Warnings) > 0 {
			t.Errorf("%s: submenu %v, problems %s %s", manifest, p.Submenu, texts(p.Errors), texts(p.Warnings))
		}
	}
}

func TestBuild(t *testing.T) {
	home(t)
	put(t, "clock", map[string]string{
		"plugin.json":       `{"name": "Clock"}`,
		"index.tsx":         "import { Button } from \"fleet\";\nimport { Card } from \"fleet/ui/basic.tsx\";\nimport { useState } from \"react\";\nimport { names } from \"./lib/names\";\nimport \"./style.css\";\nimport \"@xyflow/react/dist/style.css\";\nimport pic from \"./pic.svg\";\nexport default function Main() { const [n] = useState<number>(1); return <Card><Button>{names[n]}</Button><img src={pic} /></Card>; }\n",
		"lib/names.ts":      "export const names: string[] = [\"a\", \"b\"];\n",
		"style.css":         ".clock { color: var(--text); }\n",
		"pic.svg":           "<svg/>",
		"tsconfig.json":     `{"extends": "../.sdk/tsconfig.json"}`,
		"node_modules/x.js": "!!",
	})
	p, err := Find("clock")
	if err != nil {
		t.Fatal(err)
	}
	b := Build(p, testExports)
	if len(b.Errors)+len(b.Warnings) > 0 {
		t.Fatalf("problems: %s %s", texts(b.Errors), texts(b.Warnings))
	}
	code := string(b.Code)
	for _, want := range []string{
		`globalThis.__fleet["fleet"]`, `globalThis.__fleet["fleet/ui/basic"]`, `globalThis.__fleet["react"]`, `globalThis.__fleet["react/jsx-runtime"]`,
		"color: var(--text)", "export const __fleetCss", "data:image/svg+xml", "sourceMappingURL=data:application/json;base64,",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("the bundle has no %q", want)
		}
	}
	if again := Build(p, testExports); again.Hash != b.Hash {
		t.Errorf("the same source has two hashes: %s %s", b.Hash, again.Hash)
	}
	if b := Build(p, nil); len(b.Errors) > 0 {
		t.Errorf("without a list of exports: %s", texts(b.Errors))
	}
}

func TestBuildProblems(t *testing.T) {
	home(t)
	for _, tc := range []struct{ name, src, want string }{
		{"no such export", `import { Buton } from "fleet"; export default () => <Buton />;`, `index.tsx:1:10: No matching export in "app:fleet" for import "Buton"`},
		{"no such module", `import { Card } from "fleet/ui/Basic"; export default () => <Card />;`, `the app has no module "fleet/ui/Basic", did you mean "fleet/ui/basic"?`},
		{"no such package", `import x from "left-pad"; export default x;`, `Could not resolve "left-pad"`},
		{"no such file", `import x from "./gone"; export default x;`, `Could not resolve "./gone"`},
		{"syntax", "export default () => <div>;\n", "index.tsx:"},
	} {
		put(t, "p", map[string]string{"plugin.json": `{}`, "index.tsx": tc.src})
		if got := texts(Build(Read("p"), testExports).Errors); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	put(t, "q", map[string]string{"plugin.json": `{"main": "gone.tsx"}`})
	if got := texts(Build(Read("q"), testExports).Errors); !strings.Contains(got, "gone.tsx is missing") {
		t.Errorf("no main: %q", got)
	}
}

func TestNewBuilds(t *testing.T) {
	home(t)
	p, err := New("my-pane", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "My pane" || len(p.Errors)+len(p.Warnings) > 0 {
		t.Errorf("%+v", p)
	}
	if b := Build(p, nil); len(b.Errors) > 0 || !strings.Contains(string(b.Code), ".my-pane") {
		t.Errorf("the template does not build: %s", texts(b.Errors))
	}
	if _, err := New("my-pane", ""); err == nil {
		t.Error("made it twice")
	}
	if _, err := New("My Pane", ""); err == nil {
		t.Error("made one with a bad id")
	}
	quoted, err := New("quoted", `A "good" one`)
	if err != nil || quoted.Name != `A "good" one` {
		t.Errorf("%q, %v", quoted.Name, err)
	}
}

func TestRemove(t *testing.T) {
	dir := home(t)
	if _, err := New("gone", ""); err != nil {
		t.Fatal(err)
	}
	to, err := Remove("gone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(to, ManifestName)); err != nil || !strings.HasPrefix(to, filepath.Join(dir, ".trash")) {
		t.Errorf("moved to %s: %v", to, err)
	}
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, ManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove("linked"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, ManifestName)); err != nil {
		t.Errorf("removing a link removed what it leads to: %v", err)
	}
	if got, _ := Scan(); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
	if _, err := Remove(".."); err == nil {
		t.Error("removed ..")
	}
}

func TestStore(t *testing.T) {
	home(t)
	var s Store
	for k, v := range map[string]string{"a": `{"x": 1}`, "b": `2`} {
		if err := s.Set("p", k, json.RawMessage(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Set("p", "b", json.RawMessage("null")); err != nil {
		t.Fatal(err)
	}
	all, err := (&Store{}).All("p")
	if err != nil || len(all) != 1 || !strings.Contains(string(all["a"]), `"x"`) {
		t.Errorf("%s, %v", all, err)
	}
	if err := s.Set("p", "big", json.RawMessage(`"`+strings.Repeat("x", maxStored)+`"`)); err == nil {
		t.Error("kept too much")
	}
	if err := s.Set("../p", "a", json.RawMessage("1")); err == nil {
		t.Error("kept outside the folder")
	}
}

// watched runs a manager and collects what it tells.
type watched struct {
	m  *Manager
	mu sync.Mutex
	s  []Snapshot
}

func watch(t *testing.T) *watched {
	t.Helper()
	w := &watched{m: &Manager{Logf: t.Logf}}
	w.m.Changed = func(s Snapshot) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.s = append(w.s, s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return w
}

// until waits for a snapshot of which ok holds.
func (w *watched) until(t *testing.T, what string, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		w.mu.Lock()
		var s Snapshot
		if n := len(w.s); n > 0 {
			s = w.s[n-1]
		}
		w.mu.Unlock()
		if ok(s) {
			return s
		}
	}
	t.Fatalf("not seen: %s", what)
	return Snapshot{}
}

func (s Snapshot) find(id string) (Info, bool) {
	for _, p := range s.Plugins {
		if p.ID == id {
			return p, true
		}
	}
	return Info{}, false
}

func TestManagerFollowsChanges(t *testing.T) {
	home(t)
	w := watch(t)
	w.until(t, "the empty list", func(s Snapshot) bool { return s.Dir != "" })
	if _, err := New("live", ""); err != nil {
		t.Fatal(err)
	}
	first, _ := w.until(t, "the new one", func(s Snapshot) bool { p, ok := s.find("live"); return ok && p.Hash != "" }).find("live")
	if _, err := os.Stat(filepath.Join(buildDir(), "live", first.Hash+".js")); err != nil {
		t.Errorf("its bundle: %v", err)
	}

	put(t, "live", map[string]string{"index.tsx": "export default () => <div>;\n"})
	broken, _ := w.until(t, "the error", func(s Snapshot) bool { p, _ := s.find("live"); return len(p.Errors) > 0 }).find("live")
	if broken.Hash != first.Hash {
		t.Errorf("a broken build took the last bundle away: %q, was %q", broken.Hash, first.Hash)
	}
	if st, err := ReadStatus("live"); err != nil || st.Build.OK || len(st.Build.Errors) == 0 {
		t.Errorf("status %+v, %v", st, err)
	}

	put(t, "live", map[string]string{"index.tsx": "export default () => <p>new</p>;\n"})
	fixed, _ := w.until(t, "the fix", func(s Snapshot) bool { p, _ := s.find("live"); return len(p.Errors) == 0 && p.Hash != first.Hash }).find("live")
	for _, r := range []Report{{ID: "live", Hash: fixed.Hash, Kind: "loaded"}, {ID: "live", Kind: "runtime", Pane: "main", Message: "boom"}} {
		if err := w.m.Report(r); err != nil {
			t.Fatal(err)
		}
	}
	st, err := ReadStatus("live")
	if err != nil || !st.Build.OK || st.Window == nil || st.Window.State != "loaded" || len(st.Runtime) != 1 || st.Runtime[0].Message != "boom" {
		t.Errorf("status %+v, %v", st, err)
	}
	// Another load has a clean sheet.
	if err := w.m.Report(Report{ID: "live", Hash: fixed.Hash, Kind: "loaded"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadStatus("live"); len(st.Runtime) != 0 {
		t.Errorf("errors of the load before: %+v", st.Runtime)
	}
	if err := w.m.Report(Report{ID: "none", Kind: "loaded"}); err == nil {
		t.Error("a report on no plugin")
	}

	if _, err := Remove("live"); err != nil {
		t.Fatal(err)
	}
	w.until(t, "that it is gone", func(s Snapshot) bool { _, ok := s.find("live"); return !ok })
}

func TestWritePrunesOldBundles(t *testing.T) {
	home(t)
	for i := range 9 {
		b := Bundle{Hash: string(rune('a' + i)), Code: []byte("x")}
		if err := b.Write("p"); err != nil {
			t.Fatal(err)
		}
	}
	left, _ := filepath.Glob(filepath.Join(buildDir(), "p", "*"))
	if len(left) != 4 || filepath.Base(left[3]) != "i.js" {
		t.Errorf("left %v", left)
	}
}

func TestInstallSDK(t *testing.T) {
	home(t)
	app := t.TempDir()
	if err := InstallSDK(app); err == nil {
		t.Error("installed the SDK of an app without one")
	}
	sdk := filepath.Join(app, "sdk")
	if err := os.MkdirAll(filepath.Join(sdk, "src", "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(sdk, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("exports.json", `{"fleet": ["Button"]}`)
	write("src/ui/basic.tsx", "export {}")
	if err := InstallSDK(app); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{GuideName, "VERSION", "proto/service.proto", "src/ui/basic.tsx"} {
		if _, err := os.Stat(filepath.Join(SDKDir(), filepath.FromSlash(name))); err != nil {
			t.Error(err)
		}
	}
	if e, err := LoadExports(); err != nil || len(e["fleet"]) != 1 {
		t.Errorf("exports %v, %v", e, err)
	}
	// What was installed to typecheck with outlives another version.
	if err := os.MkdirAll(filepath.Join(SDKDir(), "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(sdk, "src", "ui", "basic.tsx")); err != nil {
		t.Fatal(err)
	}
	write("exports.json", `{"fleet": ["Button", "Card"]}`)
	if err := InstallSDK(app); err != nil {
		t.Fatal(err)
	}
	if e, _ := LoadExports(); len(e["fleet"]) != 2 {
		t.Errorf("exports %v", e)
	}
	if _, err := os.Stat(filepath.Join(SDKDir(), "node_modules", "x")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(SDKDir(), "src", "ui", "basic.tsx")); err == nil {
		t.Error("a file of the version before is left")
	}
	if got, _ := Scan(); len(got) != 0 {
		t.Errorf("the SDK counts as a plugin: %v", got)
	}
}
