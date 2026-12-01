package plugins

import (
	"archive/zip"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pack writes a zip file; a body that starts with "-> " makes a link.
func pack(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	for name, body := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o644)
		if to, ok := strings.CutPrefix(body, "-> "); ok {
			h.SetMode(fs.ModeSymlink | 0o777)
			body = to
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func entries(t *testing.T, path string) []string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var out []string
	for _, f := range z.File {
		out = append(out, f.Name)
	}
	slices.Sort(out)
	return out
}

func body(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestShare(t *testing.T) {
	home(t)
	put(t, "clock", map[string]string{
		"plugin.json": `{"name": "Clock", "version": "1.2.0", "author": "Someone"}`,
		"index.tsx": `import { pad } from "pad"; import { two } from "@s/two"; import "./ui/style.css";
export default () => <b className="clock">{pad(two)}</b>;`,
		"ui/style.css":                      ".clock { color: red }",
		"README.md":                         "A clock.",
		".env":                              "SECRET=1",
		".git/config":                       "private",
		"ui/.DS_Store":                      "x",
		"node_modules/pad/package.json":     `{"name": "pad", "main": "lib/a.js"}`,
		"node_modules/pad/lib/a.js":         `exports.pad = require("deep").pad;`,
		"node_modules/pad/lib/a.d.ts":       `export declare const pad: (n: number) => string;`,
		"node_modules/deep/index.js":        `exports.pad = (n) => String(n);`,
		"node_modules/@s/two/package.json":  `{"name": "@s/two", "module": "two.mjs"}`,
		"node_modules/@s/two/two.mjs":       `export const two = 2;`,
		"node_modules/unused/index.js":      `exports.no = 1;`,
		"node_modules/.package-lock.json":   `{}`,
		"node_modules/pad/node_modules/x/y": `not used`,
	})
	if err := os.Chmod(filepath.Join(Dir(), "clock", "README.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, "other", map[string]string{"plugin.json": `{}`, "index.tsx": "export default () => null;"})
	var store Store
	if err := store.Set("clock", "token", []byte(`"mine"`)); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "clock.zip")
	if err := Export([]string{"clock"}, to); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"clock/README.md", "clock/index.tsx",
		"clock/node_modules/@s/two/package.json", "clock/node_modules/@s/two/two.mjs",
		"clock/node_modules/deep/index.js",
		"clock/node_modules/pad/lib/a.d.ts", "clock/node_modules/pad/lib/a.js", "clock/node_modules/pad/package.json",
		"clock/plugin.json", "clock/ui/style.css",
	}
	if got := entries(t, to); !slices.Equal(got, want) {
		t.Errorf("exported %s\nwant %s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	both := filepath.Join(t.TempDir(), "both.zip")
	if err := Export([]string{"clock", "other"}, both); err != nil {
		t.Fatal(err)
	}
	if list, err := Inspect(both); err != nil || len(list) != 2 || list[0].ID != "clock" || list[1].ID != "other" {
		t.Errorf("two plugins: %v, %v", list, err)
	}
	made := Build(Read("clock"), testExports)
	if len(made.Errors) > 0 {
		t.Fatal(texts(made.Errors))
	}

	// Elsewhere, it is the same.
	home(t)
	list, err := Inspect(to)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "clock" || list[0].Folder != "clock" || list[0].Name != "Clock" || list[0].Version != "1.2.0" || list[0].Author != "Someone" || list[0].Files != len(want) || list[0].Size == 0 || len(list[0].Errors) > 0 {
		t.Errorf("inspected %+v", list)
	}
	var m Manager
	if err := m.Import(to, []Pick{{Folder: "clock", ID: "clock"}}); err != nil {
		t.Fatal(err)
	}
	if len(m.last.Plugins) != 1 || m.last.Plugins[0].Hash == "" {
		t.Errorf("not built after the import: %+v", m.last)
	}
	got := Build(Read("clock"), testExports)
	if len(got.Errors) > 0 || got.Hash != made.Hash {
		t.Errorf("imported it builds to %s, not %s: %s", got.Hash, made.Hash, texts(got.Errors))
	}
	if st, err := os.Stat(filepath.Join(Dir(), "clock", "README.md")); err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Errorf("no longer executable: %v, %v", st, err)
	}
	left, err := filepath.Glob(filepath.Join(Dir(), ".import-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("left over: %v, %v", left, err)
	}
}

func TestExportRefuses(t *testing.T) {
	home(t)
	to := filepath.Join(t.TempDir(), "x.zip")
	put(t, "shared", map[string]string{"lib.ts": "export const a = 1;"})
	put(t, "outside", map[string]string{"plugin.json": `{}`, "index.tsx": `import { a } from "../shared/lib"; export default () => a;`})
	put(t, "hidden", map[string]string{"plugin.json": `{}`, "index.tsx": `import { a } from "./.lib/a"; export default () => a;`, ".lib/a.ts": "export const a = 1;"})
	put(t, "linking", map[string]string{"plugin.json": `{}`, "index.tsx": "export default () => null;"})
	if err := os.Symlink(filepath.Join(Dir(), "shared"), filepath.Join(Dir(), "linking", "more")); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"outside": "../shared/lib.ts", "hidden": ".lib/a.ts", "linking": "more is a link to a folder", "missing": "no plugin", "..": "invalid id",
	} {
		if err := Export([]string{id}, to); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := os.Stat(to); err == nil {
		t.Error("a failed export left a file")
	}
	if err := Export(nil, to); err == nil {
		t.Error("exported nothing")
	}
	// One that does not build can be shared, to have it fixed.
	put(t, "broken", map[string]string{"plugin.json": `{}`, "index.tsx": "export default ("})
	if err := Export([]string{"broken"}, to); err != nil {
		t.Error(err)
	}
	// A link to a folder elsewhere is the plugin there.
	elsewhere := t.TempDir()
	for name, text := range map[string]string{"plugin.json": `{}`, "index.tsx": "export default () => null;"} {
		if err := os.WriteFile(filepath.Join(elsewhere, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(elsewhere, filepath.Join(Dir(), "linked")); err != nil {
		t.Fatal(err)
	}
	if err := Export([]string{"linked"}, to); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, to); !slices.Equal(got, []string{"linked/index.tsx", "linked/plugin.json"}) {
		t.Errorf("exported %v", got)
	}
}

func TestInspect(t *testing.T) {
	home(t)
	ids := func(list []Shared) string {
		var out []string
		for _, s := range list {
			out = append(out, s.Folder+"="+s.ID)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		what, file string
		files      map[string]string
		want, err  string
	}{
		{"a repository of GitHub's", "x.zip", map[string]string{"My_Clock-main/plugin.json": `{}`, "My_Clock-main/index.tsx": "", "My_Clock-main/.github/x.yml": ""}, "My_Clock-main=my-clock-main", ""},
		{"at the top", "Some Clock.fleet-plugin.zip", map[string]string{"plugin.json": `{}`, "index.tsx": ""}, ".=some-clock", ""},
		{"several", "x.zip", map[string]string{"r/plugins/a/plugin.json": `{}`, "r/plugins/b/plugin.json": `{}`, "r/README.md": ""}, "r/plugins/a=a r/plugins/b=b", ""},
		{"inner ones", "x.zip", map[string]string{"a/plugin.json": `{}`, "a/test/plugin.json": `{}`, "a/node_modules/p/plugin.json": `{}`}, "a=a", ""},
		{"of Windows", "x.zip", map[string]string{`a\plugin.json`: `{}`, `a\index.tsx`: ""}, "a=a", ""},
		{"hidden and of macOS", "x.zip", map[string]string{"a/plugin.json": `{}`, "__MACOSX/a/plugin.json": `{}`, ".claude-plugin/plugin.json": `{}`}, "a=a", ""},
		{"a long name", "x.zip", map[string]string{strings.Repeat("a", 47) + "-b/plugin.json": `{}`}, strings.Repeat("a", 47) + "-b=" + strings.Repeat("a", 47), ""},
		{"none", "x.zip", map[string]string{"a/index.tsx": ""}, "", "it has no plugin"},
		{"a link", "x.zip", map[string]string{"a/plugin.json": "-> /etc/passwd"}, "", "it has no plugin"},
		{"up and out", "x.zip", map[string]string{"a/plugin.json": `{}`, "a/../../evil": ""}, "", "outside"},
		{"up and out, of Windows", "x.zip", map[string]string{"a/plugin.json": `{}`, `..\evil`: ""}, "", "outside"},
		{"absolute", "x.zip", map[string]string{"a/plugin.json": `{}`, "/evil": ""}, "", "outside"},
	} {
		list, err := Inspect(pack(t, c.file, c.files))
		if (err == nil) != (c.err == "") || (err != nil && !strings.Contains(err.Error(), c.err)) || ids(list) != c.want {
			t.Errorf("%s: %q, %v", c.what, ids(list), err)
		}
	}
	plain := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(plain, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(plain); err == nil || !strings.Contains(err.Error(), "not a zip file") {
		t.Errorf("not a zip: %v", err)
	}
	list, err := Inspect(pack(t, "x.zip", map[string]string{"a/plugin.json": `{"api": 99}`, "b/plugin.json": `{`}))
	if err != nil || len(list) != 2 || !strings.Contains(texts(list[0].Errors), "version 99") || len(list[1].Errors) == 0 {
		t.Errorf("unusable ones: %+v, %v", list, err)
	}
}

func TestImport(t *testing.T) {
	home(t)
	file := pack(t, "x.zip", map[string]string{
		"a/plugin.json": `{"name": "New"}`, "a/index.tsx": "export default () => null;", "a/link": "-> /etc/passwd", "a/.env": "x",
		"b/plugin.json": `{}`, "b/index.tsx": "export default () => null;",
		"c/plugin.json": `{"api": 99}`,
	})
	put(t, "a", map[string]string{"plugin.json": `{"name": "Old"}`, "index.tsx": "export default () => 1;", "only-old.ts": ""})
	var store Store
	if err := store.Set("a", "kept", []byte("1")); err != nil {
		t.Fatal(err)
	}
	var m Manager
	m.Look()
	for what, picks := range map[string][]Pick{
		"a bad id":     {{Folder: "b", ID: "../b"}},
		"one id twice": {{Folder: "a", ID: "x"}, {Folder: "b", ID: "x"}},
		"not in it":    {{Folder: "a", ID: "x"}, {Folder: "z", ID: "z"}},
		"too new":      {{Folder: "a", ID: "x"}, {Folder: "c", ID: "c"}},
	} {
		if err := m.Import(file, picks); err == nil {
			t.Errorf("imported %s", what)
		}
	}
	if got, _ := Scan(); len(got) != 1 {
		t.Errorf("a refused import left %+v", got)
	}
	if err := m.Import(file, []Pick{{Folder: "a", ID: "a"}, {Folder: "b", ID: "bee"}}); err != nil {
		t.Fatal(err)
	}
	if p, err := Find("a"); err != nil || p.Name != "New" {
		t.Errorf("not replaced: %+v, %v", p, err)
	}
	if _, err := Find("bee"); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"only-old.ts", "link", ".env"} {
		if _, err := os.Lstat(filepath.Join(Dir(), "a", name)); err == nil {
			t.Errorf("%s is there", name)
		}
	}
	trash, err := filepath.Glob(filepath.Join(Dir(), ".trash", "a-*"))
	if err != nil || len(trash) != 1 || !strings.Contains(body(t, trash[0], "plugin.json"), "Old") {
		t.Errorf("the old one is not in the trash: %v, %v", trash, err)
	}
	if all, err := store.All("a"); err != nil || string(all["kept"]) != "1" {
		t.Errorf("what it keeps: %v, %v", all, err)
	}
	// In place of a link, what it links to stays as it is.
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "plugin.json"), []byte(`{"name": "Linked"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(Dir(), "b")); err != nil {
		t.Fatal(err)
	}
	if err := m.Import(file, []Pick{{Folder: "b", ID: "b"}}); err != nil {
		t.Fatal(err)
	}
	if got := body(t, elsewhere, "plugin.json"); !strings.Contains(got, "Linked") {
		t.Errorf("wrote through the link: %s", got)
	}
	if st, err := os.Lstat(filepath.Join(Dir(), "b")); err != nil || !st.IsDir() {
		t.Errorf("still a link: %v, %v", st, err)
	}
}

func TestImportIsBounded(t *testing.T) {
	home(t)
	// An archive may lie about how much is in it.
	file := pack(t, "x.zip", map[string]string{"a/plugin.json": `{}`, "a/big": strings.Repeat("0", 4096)})
	a, err := openArchive(file)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, f := range a.plugins["a"] {
		if n, err := unpackFile(f, filepath.Join(t.TempDir(), "x"), 10); f.Name == "a/big" && (err != nil || n != 11) {
			t.Errorf("unpacked %d, %v", n, err)
		}
	}
	for _, f := range a.File {
		f.UncompressedSize64 = maxShared
	}
	if err := a.sort(); err == nil || !strings.Contains(err.Error(), "too much") {
		t.Errorf("%v", err)
	}
}
