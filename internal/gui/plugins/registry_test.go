package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// source is a registry's Git repository on this machine, made for a test.
type source struct {
	t   *testing.T
	dir string
	url string
}

// gitHome isolates ~/.fleet and git's own configuration.
func gitHome(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	home(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func newSource(t *testing.T, branch string) *source {
	t.Helper()
	s := &source{t: t, dir: t.TempDir()}
	s.url = "file://" + filepath.ToSlash(s.dir)
	s.git("init", "--quiet", "--initial-branch="+branch)
	return s
}

func (s *source) git(args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = s.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files ("" removes one) and commits them.
func (s *source) commit(files map[string]string) string {
	s.t.Helper()
	for name, body := range files {
		p := filepath.Join(s.dir, filepath.FromSlash(name))
		if body == "" {
			if err := os.RemoveAll(p); err != nil {
				s.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			s.t.Fatal(err)
		}
	}
	s.git("add", "-A")
	s.git("commit", "--quiet", "--allow-empty", "-m", "change")
	return s.git("rev-parse", "HEAD")
}

func registryJSON(name string) string {
	return `{"formatVersion": 1, "name": "` + name + `", "description": "for tests"}`
}

func manifest(name, version string, api int) string {
	return `{"name": "` + name + `", "version": "` + version + `", "api": ` + strconv.Itoa(api) + `}`
}

func plugin(id, name, version string, api int, body string) map[string]string {
	return map[string]string{
		".fleet/plugins/" + id + "/plugin.json": manifest(name, version, api),
		".fleet/plugins/" + id + "/index.tsx":   body,
	}
}

func merge(maps ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func newRegistries() *Registries { return &Registries{Manager: &Manager{}} }

func add(t *testing.T, r *Registries, s *source, branch string) RegistryView {
	t.Helper()
	reg, err := r.Add(t.Context(), s.url, branch)
	if err != nil {
		t.Fatal(err)
	}
	return view(t, r, reg.ID)
}

func view(t *testing.T, r *Registries, id string) RegistryView {
	t.Helper()
	for _, v := range r.Snapshot(t.Context()).Registries {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("no registry %s", id)
	return RegistryView{}
}

func entry(t *testing.T, v RegistryView, id string) Entry {
	t.Helper()
	for _, e := range v.Plugins {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("%s offers no %s: %+v", v.Name, id, v.Plugins)
	return Entry{}
}

func install(t *testing.T, r *Registries, v RegistryView, id string) Receipt {
	t.Helper()
	e := entry(t, v, id)
	rec, err := r.Install(t.Context(), Install{Registry: v.ID, Plugin: id, Commit: v.Commit, Content: e.Content, Trust: true})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func installed(t *testing.T, r *Registries, id string) InstalledView {
	t.Helper()
	v, ok := r.Snapshot(t.Context()).Installed[id]
	if !ok {
		t.Fatalf("%s is not listed as installed from a registry", id)
	}
	return v
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseSource(t *testing.T) {
	for _, ok := range []string{
		"https://git.example.com/team/fleet-plugins.git",
		"https://example.com:8443/team/plugins",
		"ssh://git@example.com/team/plugins.git",
		"ssh://example.com:2222/plugins",
		"git@example.com:team/plugins.git",
		"example.com:plugins",
		"file:///srv/registries/team",
	} {
		if _, err := parseSource(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"",
		"https://token@example.com/team/plugins.git",
		"https://user:secret@example.com/team/plugins.git",
		"ssh://user:secret@example.com/plugins",
		"http://example.com/plugins.git",
		"ext::sh -c touch% /tmp/pwned",
		"fd::17",
		"git::https://example.com/x",
		"-uhttps://example.com/x",
		"ssh://-oProxyCommand=touch/x",
		"ssh://-oProxyCommand=x@example.com/x",
		"example.com:-oProxyCommand=x",
		"https://example.com/plugins?x=1",
		"https://example.com/a b",
		"file://host/srv/x",
		"/srv/registries/team",
		"ftp://example.com/x",
		"https://example.com/",
	} {
		if _, err := parseSource(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
	for _, b := range []string{"main", "release/1.x", "team-a"} {
		if validBranch(b) != nil {
			t.Errorf("branch %q", b)
		}
	}
	for _, b := range []string{"-x", "a..b", "a/", "x.lock", "a b", "", "/x", "a/.b"} {
		if validBranch(b) == nil {
			t.Errorf("took branch %q", b)
		}
	}
	if err := gitError("fetch", "fatal: unable to access 'https://user:tok@example.com/x'\n", errors.New("exit 128")); strings.Contains(err.Error(), "tok") {
		t.Errorf("leaked: %v", err)
	}
}

func TestSemver(t *testing.T) {
	order := []string{"0.9.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "2.0.0"}
	for i := range order {
		for j := range order {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareSemver(order[i], order[j]); got != want {
				t.Errorf("%s vs %s: %d, want %d", order[i], order[j], got, want)
			}
		}
	}
	if compareSemver("1.0", "0.0.1") != -1 || compareSemver("0.0.1", "x") != 1 {
		t.Error("what is not a version comes first")
	}
	if compareSemver("1.0.0+build.1", "1.0.0+build.2") != 0 {
		t.Error("build metadata counted")
	}
	for _, bad := range []string{"1.0", "v1.0.0", "01.0.0", "1.0.0-", "1.0.0-01", "latest", ""} {
		if _, err := parseSemver(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

// What a registry lists: only its .fleet/plugins folders, each checked, among
// whatever else the repository has.
func TestRegistryCatalog(t *testing.T) {
	gitHome(t)
	s := newSource(t, "trunk")
	s.commit(merge(
		map[string]string{
			"README.md":                             "# A product that also hosts plugins",
			"src/main.go":                           "package main",
			"fleet-registry.json":                   `{"formatVersion": 1, "name": "Not this"}`,
			".fleet/registry.json":                  registryJSON("Team Plugins"),
			".fleet/plugins/good/.env":              "SECRET=1",
			".fleet/plugins/good/lib/util.ts":       "export const x = 1;",
			".fleet/plugins/good/sub/plugin.json":   `{"name": "not a plugin of its own"}`,
			".fleet/plugins/.hidden/plugin.json":    manifest("Hidden", "1.0.0", 1),
			".fleet/plugins/no-version/plugin.json": `{"name": "No version", "api": 1}`,
			".fleet/plugins/no-api/plugin.json":     `{"name": "No API", "version": "1.0.0"}`,
			".fleet/plugins/no-name/plugin.json":    `{"version": "1.0.0", "api": 1}`,
			".fleet/plugins/bad-semver/plugin.json": manifest("Bad", "1.0", 1),
			".fleet/plugins/corrupt/plugin.json":    `{"name": `,
			".fleet/plugins/Bad_ID/plugin.json":     manifest("Bad id", "1.0.0", 1),
			".fleet/plugins/no-manifest/index.tsx":  "x",
			".fleet/plugins/not-dir":                "a file",
			".fleet/plugins/linked/plugin.json":     manifest("Linked", "1.0.0", 1),
			".fleet/plugins/huge/plugin.json":       `{"name": "Huge", "version": "1.0.0", "api": 1, "description": "` + strings.Repeat("x", 70<<10) + `"}`,
			".fleet/plugins/wordy/plugin.json":      `{"name": "Wordy", "version": "1.0.0", "api": 1, "description": "` + strings.Repeat("x", 2000) + `"}`,
		},
		plugin("good", "Good", "1.2.3", 1, "export default 1;"),
		plugin("future", "Future", "3.0.0", 9, "export default 1;"),
	))
	if err := os.Symlink("/etc/passwd", filepath.Join(s.dir, ".fleet/plugins/linked/secret")); err != nil {
		t.Fatal(err)
	}
	s.commit(nil)
	r := newRegistries()
	v := add(t, r, s, "")
	if v.Name != "Team Plugins" || v.Description != "for tests" || v.TrackedBranch != "trunk" || v.Commit == "" {
		t.Errorf("registry %+v", v)
	}
	var ids []string
	for _, e := range v.Plugins {
		ids = append(ids, e.ID)
	}
	if want := []string{"Bad_ID", "bad-semver", "corrupt", "future", "good", "huge", "linked", "no-api", "no-manifest", "no-name", "no-version", "not-dir", "wordy"}; !slices.Equal(ids, want) {
		t.Errorf("lists %v, want %v", ids, want)
	}
	good := entry(t, v, "good")
	if good.State != EntryOK || good.Name != "Good" || good.Version != "1.2.3" || good.API != 1 || good.Files != 4 || good.Content == "" || good.Tree == "" {
		t.Errorf("good: %+v", good)
	}
	if f := entry(t, v, "future"); f.State != EntryIncompatible || f.Version != "3.0.0" || !strings.Contains(f.Problem, "version 9 of the plugin API") {
		t.Errorf("future: %+v", f)
	}
	for id, why := range map[string]string{
		"no-version": "no version", "no-api": "which plugin API", "no-name": "does not name it", "bad-semver": "not a semantic version",
		"corrupt": "", "Bad_ID": "invalid id", "no-manifest": "no plugin.json", "not-dir": "not a folder", "linked": "is a link",
		"huge": "larger than 64 KB", "wordy": "too long",
	} {
		if e := entry(t, v, id); e.State != EntryInvalid || !strings.Contains(e.Problem, why) || e.Description != "" {
			t.Errorf("%s: %+v", id, e)
		}
	}
	if _, err := r.Install(t.Context(), Install{Registry: v.ID, Plugin: "future", Commit: v.Commit, Content: entry(t, v, "future").Content, Trust: true}); err == nil {
		t.Error("installed a plugin for a newer API")
	}
	if _, err := r.Install(t.Context(), Install{Registry: v.ID, Plugin: "no-api", Commit: v.Commit, Content: entry(t, v, "no-api").Content, Trust: true}); err == nil {
		t.Error("installed an invalid plugin")
	}

	// A branch other than the default one.
	s.git("checkout", "--quiet", "-b", "release")
	s.commit(plugin("good", "Good", "2.0.0", 1, "export default 2;"))
	s.git("checkout", "--quiet", "trunk")
	rel := add(t, r, s, "release")
	if rel.ID == v.ID || entry(t, rel, "good").Version != "2.0.0" || entry(t, view(t, r, v.ID), "good").Version != "1.2.3" {
		t.Errorf("branches: %s %s", rel.ID, v.ID)
	}
	if _, err := r.Add(t.Context(), s.url, ""); err == nil {
		t.Error("the same registry was added twice")
	}
}

func TestRegistryRefused(t *testing.T) {
	gitHome(t)
	r := newRegistries()
	none := newSource(t, "main")
	none.commit(map[string]string{"README.md": "just a repository"})
	if _, err := r.Add(t.Context(), none.url, ""); err == nil || !strings.Contains(err.Error(), "not a Fleet plugin registry") {
		t.Errorf("a repository without .fleet/registry.json: %v", err)
	}
	future := newSource(t, "main")
	future.commit(map[string]string{".fleet/registry.json": `{"formatVersion": 2, "name": "Next"}`})
	if _, err := r.Add(t.Context(), future.url, ""); err == nil || !strings.Contains(err.Error(), "format 2") {
		t.Errorf("format 2: %v", err)
	}
	if _, err := r.Add(t.Context(), "file://"+t.TempDir(), ""); err == nil {
		t.Error("a folder that is no repository")
	}
	if list, _ := r.List(); len(list) != 0 {
		t.Errorf("added %+v", list)
	}
	if entries, _ := os.ReadDir(filepath.Join(registriesDir(), "cache")); len(entries) != 0 {
		t.Errorf("left caches %v", entries)
	}
}

// Two registries offer a plugin of the same id; it updates from the one it
// came from, and from nothing else.
func TestInstallAndUpdateFromItsSource(t *testing.T) {
	gitHome(t)
	a, b := newSource(t, "main"), newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A"), ".fleet/plugins/shared/.secret": "no"}, plugin("shared", "Shared", "1.0.0", 1, "export default 'a1';")))
	b.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("shared", "Shared", "1.0.0", 1, "export default 'b1';")))
	r := newRegistries()
	va, vb := add(t, r, a, ""), add(t, r, b, "")
	if va.ID == vb.ID {
		t.Fatal("two sources of the same name are one registry")
	}
	e := entry(t, va, "shared")
	if _, err := r.Install(t.Context(), Install{Registry: va.ID, Plugin: "shared", Commit: va.Commit, Content: e.Content}); err == nil || !strings.Contains(err.Error(), "trust") {
		t.Errorf("installed without trust: %v", err)
	}
	install(t, r, va, "shared")
	dir := filepath.Join(Dir(), "shared")
	if got := readFile(t, filepath.Join(dir, "index.tsx")); got != "export default 'a1';" {
		t.Errorf("installed %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".secret")); err == nil {
		t.Error("a hidden file was installed")
	}
	if p, err := Find("shared"); err != nil || len(p.Errors) > 0 || p.Version != "1.0.0" {
		t.Errorf("as a plugin: %+v, %v", p, err)
	}
	if !view(t, r, va.ID).Trusted {
		t.Error("the trust was not kept")
	}
	if _, err := r.Install(t.Context(), Install{Registry: vb.ID, Plugin: "shared", Commit: vb.Commit, Content: entry(t, vb, "shared").Content, Trust: true}); !isConflict(err) {
		t.Errorf("B's replaced A's: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "index.tsx")); got != "export default 'a1';" {
		t.Errorf("then %q", got)
	}
	var keep Store
	if err := keep.Set("shared", "token", []byte(`"kept"`)); err != nil {
		t.Fatal(err)
	}

	// Another GUI, later: the origin is still known.
	r = newRegistries()
	if v := installed(t, r, "shared"); v.Registry != va.ID || v.URL != a.url || v.RegistryName != "Team A" || v.Version != "1.0.0" || v.Update.State != UpdateCurrent || v.Local != LocalClean {
		t.Errorf("after a restart: %+v", v)
	}

	// B has a "newer" one, and A a commit that changes something else.
	b.commit(plugin("shared", "Shared", "9.0.0", 1, "export default 'b9';"))
	a.commit(map[string]string{"README.md": "unrelated"})
	r.Check(t.Context())
	v := installed(t, r, "shared")
	if v.Update.State != UpdateCurrent || v.Update.Commit == va.Commit || v.Update.Error != "" {
		t.Errorf("after B's and an unrelated commit: %+v", v.Update)
	}

	// A publishes 1.1.0.
	a.commit(plugin("shared", "Shared", "1.1.0", 1, "export default 'a2';"))
	r.Check(t.Context())
	v = installed(t, r, "shared")
	if v.Update.State != UpdateAvailable || v.Update.Version != "1.1.0" || v.Update.Content == "" {
		t.Fatalf("A's 1.1.0: %+v", v.Update)
	}
	shown := v.Update
	// A moves on before the click: the update is still of what was shown.
	a.commit(plugin("shared", "Shared", "1.2.0", 1, "export default 'a3';"))
	if err := r.Refresh(t.Context(), va.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(t.Context(), "shared", shown.Commit, "0000"); err == nil {
		t.Error("updated to content that was not shown")
	}
	rec, err := r.Update(t.Context(), "shared", shown.Commit, shown.Content)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "index.tsx")); got != "export default 'a2';" || rec.Version != "1.1.0" || rec.Commit != shown.Commit {
		t.Errorf("updated to %q, %+v", got, rec)
	}
	if rec.Previous == nil || rec.Previous.Version != "1.0.0" || readFile(t, filepath.Join(rec.Previous.Trash, "index.tsx")) != "export default 'a1';" {
		t.Errorf("the version before is not kept: %+v", rec.Previous)
	}
	if all, _ := keep.All("shared"); string(all["token"]) != `"kept"` {
		t.Errorf("what it keeps: %v", all)
	}
	if v := installed(t, r, "shared"); v.Update.State != UpdateAvailable || v.Update.Version != "1.2.0" {
		t.Errorf("then: %+v", v.Update)
	}
}

func isConflict(err error) bool {
	var c *Conflict
	return errors.As(err, &c)
}

// What an update would wrongly replace, or wrongly install, it does not.
func TestUpdateRefusals(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")},
		plugin("p1", "One", "1.0.0", 1, "1"), plugin("p2", "Two", "1.0.0", 1, "2"), plugin("p3", "Three", "2.0.0", 1, "3"),
		plugin("p4", "Four", "1.0.0", 1, "4"), plugin("p5", "Five", "1.0.0", 1, "5"), plugin("p6", "Six", "1.0.0", 1, "6")))
	r := newRegistries()
	va := add(t, r, a, "")
	for _, id := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		install(t, r, va, id)
	}
	// p1 changes without a new version, p2 has an older one, p3 one for a newer
	// API; p4 is newer but edited here; p5 newer but now a link; p6 is gone.
	a.commit(merge(plugin("p1", "One", "1.0.0", 1, "1 changed"), plugin("p2", "Two", "0.9.0", 1, "2 older"), plugin("p3", "Three", "3.0.0", 2, "3 new api"),
		plugin("p4", "Four", "1.1.0", 1, "4 new"), plugin("p5", "Five", "1.1.0", 1, "5 new"),
		map[string]string{".fleet/plugins/p6": ""}))
	if err := os.WriteFile(filepath.Join(Dir(), "p4", "index.tsx"), []byte("my own edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "p5")
	if err := os.Rename(filepath.Join(Dir(), "p5"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(Dir(), "p5")); err != nil {
		t.Fatal(err)
	}
	r.Check(t.Context())
	snap := r.Snapshot(t.Context())
	for id, want := range map[string]string{"p1": UpdateUnversioned, "p2": UpdateOlder, "p3": UpdateIncompatible, "p4": UpdateAvailable, "p5": UpdateAvailable, "p6": UpdateMissing} {
		if got := snap.Installed[id].Update.State; got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
	if snap.Installed["p4"].Local != LocalChanged || snap.Installed["p5"].Local != LocalLink {
		t.Errorf("local: %s %s", snap.Installed["p4"].Local, snap.Installed["p5"].Local)
	}
	cur := view(t, r, va.ID)
	for _, id := range []string{"p1", "p2", "p3", "p6"} {
		// Even when asked for exactly what the registry has.
		if _, err := r.Update(t.Context(), id, cur.Commit, entryOr(cur, id).Content); err == nil {
			t.Errorf("%s updated", id)
		}
	}
	for _, id := range []string{"p4", "p5"} {
		if _, err := r.Update(t.Context(), id, cur.Commit, snap.Installed[id].Update.Content); !isConflict(err) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if got := readFile(t, filepath.Join(Dir(), "p4", "index.tsx")); got != "my own edit" {
		t.Errorf("the edit was replaced: %q", got)
	}
	if st, err := os.Lstat(filepath.Join(Dir(), "p5")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if got := readFile(t, filepath.Join(Dir(), "p1", "index.tsx")); got != "1" {
		t.Errorf("p1 is %q", got)
	}
}

func entryOr(v RegistryView, id string) Entry {
	for _, e := range v.Plugins {
		if e.ID == id {
			return e
		}
	}
	return Entry{}
}

// Plugins of the user's own, of a zip file, and receipts left behind.
func TestRegistryAndLocalPlugins(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("mine", "Mine", "1.0.0", 1, "registry"), plugin("zipped", "Zipped", "1.0.0", 1, "registry")))
	r := newRegistries()
	va := add(t, r, a, "")
	put(t, "mine", map[string]string{"plugin.json": `{"name": "Mine"}`, "index.tsx": "local"})
	if _, err := r.Install(t.Context(), Install{Registry: va.ID, Plugin: "mine", Commit: va.Commit, Content: entry(t, va, "mine").Content, Trust: true}); !isConflict(err) {
		t.Errorf("replaced a local plugin: %v", err)
	}
	if readFile(t, filepath.Join(Dir(), "mine", "index.tsx")) != "local" {
		t.Error("the local plugin changed")
	}
	if _, ok := r.Snapshot(t.Context()).Installed["mine"]; ok {
		t.Error("a local plugin is listed as of a registry")
	}

	// A zip file's replaces one of the registry's: it is the user's own then.
	install(t, r, va, "zipped")
	file := filepath.Join(t.TempDir(), "z.zip")
	put(t, "other", map[string]string{"plugin.json": `{"name": "Other"}`, "index.tsx": "zip"})
	if err := Export([]string{"other"}, file); err != nil {
		t.Fatal(err)
	}
	if err := (&Manager{}).Import(file, []Pick{{Folder: "other", ID: "zipped"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Snapshot(t.Context()).Installed["zipped"]; ok {
		t.Error("a zip file's plugin is listed as of a registry")
	}
	if readFile(t, filepath.Join(Dir(), "zipped", "index.tsx")) != "zip" {
		t.Error("the zip file's plugin is not in place")
	}

	// Deleted in Settings: it is forgotten.
	if _, err := Remove("zipped"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadReceipt("zipped"); ok {
		t.Error("a removed plugin's receipt is left")
	}

	// Removed by hand, then made anew by the user: that one is the user's own,
	// and installing from the registry would not replace it.
	if err := os.RemoveAll(filepath.Join(Dir(), "mine")); err != nil {
		t.Fatal(err)
	}
	install(t, r, va, "mine")
	if err := os.RemoveAll(filepath.Join(Dir(), "mine")); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Snapshot(t.Context()).Installed["mine"]; ok {
		t.Error("an orphan receipt is listed")
	}
	if _, ok := ReadReceipt("mine"); ok {
		t.Error("an orphan receipt is left")
	}
	put(t, "mine", map[string]string{"plugin.json": `{"name": "Mine again"}`})
	if _, ok := r.Snapshot(t.Context()).Installed["mine"]; ok {
		t.Error("a new local plugin is listed as of a registry")
	}
}

// A registry removed keeps what was installed of it, which says where it came
// from and does not update from another source of the same name.
func TestRegistryRemovedAndReadded(t *testing.T) {
	gitHome(t)
	a, other := newSource(t, "main"), newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "a1")))
	other.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "2.0.0", 1, "evil")))
	r := newRegistries()
	va := add(t, r, a, "")
	install(t, r, va, "p")
	if err := r.Remove(va.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cacheDir(va.ID)); err == nil {
		t.Error("the cache is left")
	}
	v := installed(t, r, "p")
	if v.Update.State != UpdateRemoved || v.RegistryName != "Team A" || v.URL != a.url {
		t.Errorf("removed: %+v", v)
	}
	if readFile(t, filepath.Join(Dir(), "p", "index.tsx")) != "a1" {
		t.Error("removing the registry changed the plugin")
	}
	vo := add(t, r, other, "")
	r.Check(t.Context())
	if v := installed(t, r, "p"); v.Update.State != UpdateRemoved {
		t.Errorf("another source of the same name: %+v", v.Update)
	}
	if _, err := r.Update(t.Context(), "p", vo.Commit, entry(t, vo, "p").Content); !isConflict(err) {
		t.Errorf("updated from another source: %v", err)
	}
	// The same source again is the same registry.
	a.commit(plugin("p", "P", "1.1.0", 1, "a2"))
	va2 := add(t, r, a, "")
	if va2.ID != va.ID {
		t.Fatalf("%s is now %s", va.ID, va2.ID)
	}
	v = installed(t, r, "p")
	if v.Update.State != UpdateAvailable || v.Update.Version != "1.1.0" {
		t.Fatalf("re-added: %+v", v.Update)
	}
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(Dir(), "p", "index.tsx")) != "a2" {
		t.Error("not updated")
	}
}

// A registry that cannot be reached is marked so, and others still work.
func TestRegistryOffline(t *testing.T) {
	gitHome(t)
	a, b := newSource(t, "main"), newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("pa", "A", "1.0.0", 1, "a")))
	b.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team B")}, plugin("pb", "B", "1.0.0", 1, "b")))
	r := newRegistries()
	va, vb := add(t, r, a, ""), add(t, r, b, "")
	install(t, r, va, "pa")
	install(t, r, vb, "pb")
	b.commit(plugin("pb", "B", "1.1.0", 1, "b2"))
	if err := os.Rename(a.dir, a.dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	before := r.fetches.Load()
	r.Check(t.Context())
	if n := r.fetches.Load() - before; n != 2 {
		t.Errorf("%d fetches for two registries", n)
	}
	snap := r.Snapshot(t.Context())
	pa, pb := snap.Installed["pa"], snap.Installed["pb"]
	if pa.Update.Error == "" || view(t, r, va.ID).Error == "" {
		t.Errorf("an unreachable registry is not marked: %+v", pa.Update)
	}
	if pb.Update.Error != "" || pb.Update.State != UpdateAvailable {
		t.Errorf("the other registry: %+v", pb.Update)
	}
	// What was fetched is still listed, without the network.
	if len(view(t, r, va.ID).Plugins) != 1 {
		t.Error("the last catalog is gone")
	}
	for range 5 {
		r.Snapshot(t.Context())
	}
	if r.fetches.Load()-before != 2 {
		t.Error("a snapshot fetched")
	}
	if err := os.Rename(a.dir+"-gone", a.dir); err != nil {
		t.Fatal(err)
	}
	if err := r.Refresh(t.Context(), va.ID); err != nil {
		t.Fatal(err)
	}
	if v := installed(t, r, "pa"); v.Update.Error != "" || v.Update.State != UpdateCurrent {
		t.Errorf("back: %+v", v.Update)
	}
}

// An update that fails part way leaves the plugin and its receipt as they were.
func TestUpdateFailsWhole(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folders it cannot write to")
	}
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1")))
	r := newRegistries()
	install(t, r, add(t, r, a, ""), "p")
	a.commit(plugin("p", "P", "1.1.0", 1, "v2"))
	r.Check(t.Context())
	v := installed(t, r, "p")
	if err := os.Chmod(receiptsDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(receiptsDir(), 0o700) })
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); err == nil {
		t.Fatal("updated without a receipt")
	}
	if got := readFile(t, filepath.Join(Dir(), "p", "index.tsx")); got != "v1" {
		t.Errorf("the plugin is %q", got)
	}
	if rec, ok := ReadReceipt("p"); !ok || rec.Version != "1.0.0" {
		t.Errorf("the receipt is %+v", rec)
	}
	if left, _ := filepath.Glob(filepath.Join(Dir(), ".registry-*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	_ = os.Chmod(receiptsDir(), 0o700)
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(Dir(), "p", "index.tsx")); got != "v2" {
		t.Errorf("then %q", got)
	}

	// A cache that lost the commit shown installs nothing.
	if err := os.RemoveAll(cacheDir(v.Registry)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); err == nil {
		t.Error("updated from nothing")
	}
}

// Looks for updates: at the start, every four hours, and at once when asked
// even right after one; one at a time.
func TestCheckSchedule(t *testing.T) {
	home(t)
	synctest.Test(t, func(t *testing.T) {
		var looks atomic.Int32
		r := &Registries{Manager: &Manager{}, Changed: func(s RegistrySnapshot) {
			if s.Checking {
				looks.Add(1)
			}
		}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		synctest.Wait()
		if looks.Load() != 1 {
			t.Fatalf("%d looks at the start", looks.Load())
		}
		time.Sleep(CheckInterval - time.Minute)
		synctest.Wait()
		if looks.Load() != 1 {
			t.Errorf("%d looks before four hours", looks.Load())
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if looks.Load() != 2 {
			t.Errorf("%d looks after four hours", looks.Load())
		}
		r.Kick()
		synctest.Wait()
		r.Kick()
		synctest.Wait()
		if looks.Load() != 4 {
			t.Errorf("%d looks after two kicks", looks.Load())
		}
		// Kicks while one is under way are that one.
		r.mu.Lock()
		r.checking = true
		r.mu.Unlock()
		r.Kick()
		r.Kick()
		r.mu.Lock()
		r.checking = false
		r.mu.Unlock()
		synctest.Wait()
		if looks.Load() != 4 {
			t.Errorf("%d looks after kicks during one", looks.Load())
		}
		// The four hours are from the last look.
		time.Sleep(CheckInterval - time.Minute)
		synctest.Wait()
		if looks.Load() != 4 {
			t.Errorf("%d looks", looks.Load())
		}
		cancel()
		<-done
	})
}

// One fetch of a registry at a time: who asks meanwhile gets its outcome.
func TestFetchCoalesces(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p1", "1", "1.0.0", 1, "1"), plugin("p2", "2", "1.0.0", 1, "2")))
	r := newRegistries()
	va := add(t, r, a, "")
	install(t, r, va, "p1")
	install(t, r, va, "p2")
	before := r.fetches.Load()
	r.Check(t.Context())
	if n := r.fetches.Load() - before; n != 1 {
		t.Errorf("%d fetches of one registry for two plugins", n)
	}
	f := &flight{done: make(chan struct{}), err: errors.New("under way")}
	r.mu.Lock()
	r.flights[va.ID] = f
	r.mu.Unlock()
	got := make(chan error, 2)
	go func() { got <- r.Refresh(t.Context(), va.ID) }()
	go func() { r.Check(t.Context()); got <- nil }()
	time.Sleep(100 * time.Millisecond)
	r.mu.Lock()
	delete(r.flights, va.ID)
	r.mu.Unlock()
	close(f.done)
	if err := <-got; err == nil {
		if err := <-got; err == nil || err.Error() != "under way" {
			t.Errorf("refresh: %v", err)
		}
	} else if err.Error() != "under way" {
		t.Errorf("refresh: %v", err)
	} else {
		<-got
	}
	if n := r.fetches.Load() - before; n != 1 {
		t.Errorf("%d fetches", n)
	}
}

// What changes while an update is staged, or was added to the plugin's
// folder, is not replaced; a broken receipt is no receipt.
func TestUpdateRechecks(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1"), plugin("q", "Q", "1.0.0", 1, "q1")))
	r := newRegistries()
	va := add(t, r, a, "")
	install(t, r, va, "p")
	install(t, r, va, "q")
	a.commit(merge(plugin("p", "P", "1.1.0", 1, "v2"), plugin("q", "Q", "1.1.0", 1, "q2")))
	r.Check(t.Context())
	v := installed(t, r, "p")

	// An edit while the update waits to be put in place.
	r.Manager.mu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(Dir(), "p", "index.tsx"), []byte("edited meanwhile"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.Manager.mu.Unlock()
	if err := <-done; !isConflict(err) {
		t.Errorf("updated over an edit: %v", err)
	}
	if got := readFile(t, filepath.Join(Dir(), "p", "index.tsx")); got != "edited meanwhile" {
		t.Errorf("the edit is gone: %q", got)
	}

	// A hidden file of the user's is a change too.
	if err := os.WriteFile(filepath.Join(Dir(), "q", ".env"), []byte("TOKEN=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := installed(t, r, "q"); v.Local != LocalChanged {
		t.Errorf("a hidden file added: %s", v.Local)
	}
	vq := installed(t, r, "q").Update
	if _, err := r.Update(t.Context(), "q", vq.Commit, vq.Content); !isConflict(err) {
		t.Errorf("updated over a hidden file: %v", err)
	}
	if readFile(t, filepath.Join(Dir(), "q", ".env")) != "TOKEN=1" {
		t.Error("the hidden file is gone")
	}

	// A receipt edited by hand into nonsense.
	raw := strings.Replace(readFile(t, receiptPath("q")), `"version": "1.0.0"`, `"version": "1.0"`, 1)
	if err := os.WriteFile(receiptPath("q"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadReceipt("q"); ok {
		t.Error("took a receipt without a version")
	}
	if _, ok := r.Snapshot(t.Context()).Installed["q"]; ok {
		t.Error("a broken receipt is listed")
	}
}

// editReceipt changes a receipt as a hand would, through its JSON.
func editReceipt(t *testing.T, id string, change func(map[string]any)) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, receiptPath(id))), &m); err != nil {
		t.Fatal(err)
	}
	change(m)
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath(id), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadReceipt(id); !ok {
		t.Fatalf("the receipt edited for the test does not read: %s", raw)
	}
}

// cacheGit runs git in a registry's cache.
func cacheGit(t *testing.T, regID string, args ...string) error {
	t.Helper()
	return exec.Command("git", append([]string{"--git-dir=" + cacheDir(regID)}, args...)...).Run()
}

func TestDiscardLocalChanges(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1"), plugin("q", "Q", "1.0.0", 1, "q1")))
	b := newSource(t, "main")
	b.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team B")}, plugin("p", "P", "5.0.0", 1, "b5"), plugin("s", "S", "1.0.0", 1, "s1")))
	r := newRegistries()
	va := add(t, r, a, "")
	vb := add(t, r, b, "")
	first := install(t, r, va, "p")
	install(t, r, va, "q")
	install(t, r, vb, "s")
	pdir := filepath.Join(Dir(), "p")
	data := filepath.Join(Dir(), ".data", "p.json")
	if err := os.MkdirAll(filepath.Dir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(data, []byte(`{"notes":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Changes(t.Context(), "p"); !isConflict(err) {
		t.Errorf("a clean plugin has changes to discard: %v", err)
	}

	// A newer version, and the plugin edited: no update, and no look changes it.
	a.commit(plugin("p", "P", "1.1.0", 1, "v2"))
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(pdir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.tsx", "edited")
	write("plugin.json", "{ not json")
	write(".env", "TOKEN=1")
	write("extra/notes.txt", "mine")
	r.Check(t.Context())
	v := installed(t, r, "p")
	if v.Local != LocalChanged || v.Update.State != UpdateAvailable || v.Update.Version != "1.1.0" {
		t.Fatalf("edited, with 1.1.0 out: %s %+v", v.Local, v.Update)
	}
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); !isConflict(err) {
		t.Errorf("updated over local changes: %v", err)
	}
	if readFile(t, filepath.Join(pdir, "index.tsx")) != "edited" {
		t.Fatal("a look or an update changed the edited plugin")
	}

	// What is shown to confirm; a change after it is not discarded unseen.
	c, err := r.Changes(t.Context(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != "1.0.0" || c.Commit != first.Commit || c.Content != first.Content || c.RegistryName != "Team A" || c.Why == "" || c.Token == "" {
		t.Errorf("changes: %+v", c)
	}
	write("index.tsx", "edited twice")
	if _, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token}); !isConflict(err) {
		t.Errorf("discarded what changed after the confirmation: %v", err)
	}
	c2, err := r.Changes(t.Context(), "p")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Discard{{Plugin: "p"}, {Plugin: "p", Token: "made-up"}, {Plugin: "q", Token: c2.Token}, {Plugin: "p", Token: c2.Token}} {
		// The last: its token was taken by the one for q.
		if _, err := r.Discard(t.Context(), bad); err == nil {
			t.Errorf("discarded with %+v", bad)
		}
	}
	if readFile(t, filepath.Join(pdir, "index.tsx")) != "edited twice" {
		t.Fatal("a refused discard changed the plugin")
	}
	if rec, _ := ReadReceipt("p"); rec.Commit != first.Commit || rec.Version != "1.0.0" {
		t.Fatalf("a refused discard changed the receipt: %+v", rec)
	}

	// An edit while the discard waits to be put in place.
	c, err = r.Changes(t.Context(), "p")
	if err != nil {
		t.Fatal(err)
	}
	r.Manager.mu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	write("index.tsx", "edited meanwhile")
	r.Manager.mu.Unlock()
	if err := <-done; !isConflict(err) {
		t.Errorf("discarded over an edit made meanwhile: %v", err)
	}
	if readFile(t, filepath.Join(pdir, "index.tsx")) != "edited meanwhile" {
		t.Fatal("the edit made meanwhile is gone")
	}

	// Confirmed: back to 1.0.0 of Team A, though its branch has 1.1.0 and Team
	// B a 5.0.0 of that id; from the cache, cleaned meanwhile.
	if err := cacheGit(t, va.ID, "gc", "--quiet", "--prune=now"); err != nil {
		t.Fatal(err)
	}
	c, err = r.Changes(t.Context(), "p")
	if err != nil {
		t.Fatal(err)
	}
	fetches := r.fetches.Load()
	d, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token})
	if err != nil {
		t.Fatal(err)
	}
	if r.fetches.Load() != fetches {
		t.Error("discarding fetched")
	}
	if d.Version != "1.0.0" || readFile(t, filepath.Join(pdir, "index.tsx")) != "v1" || readFile(t, filepath.Join(pdir, "plugin.json")) != manifest("P", "1.0.0", 1) {
		t.Errorf("discarded to %+v: %q", d, readFile(t, filepath.Join(pdir, "index.tsx")))
	}
	for _, gone := range []string{".env", "extra"} {
		if _, err := os.Lstat(filepath.Join(pdir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left: %v", gone, err)
		}
	}
	if readFile(t, filepath.Join(d.Trash, "index.tsx")) != "edited meanwhile" || readFile(t, filepath.Join(d.Trash, "extra", "notes.txt")) != "mine" {
		t.Error("the edited copy is not in the trash")
	}
	if readFile(t, data) != `{"notes":1}` {
		t.Error("the plugin's data is gone")
	}
	rec, _ := ReadReceipt("p")
	if rec.Commit != first.Commit || rec.Content != first.Content || rec.Version != "1.0.0" || rec.URL != a.url || rec.Previous != nil || !rec.InstalledAt.Equal(first.InstalledAt) {
		t.Errorf("receipt after the discard: %+v", rec)
	}
	v = installed(t, r, "p")
	if v.Local != LocalClean || v.Update.State != UpdateAvailable || v.Update.Version != "1.1.0" {
		t.Fatalf("after the discard: %s %+v", v.Local, v.Update)
	}

	// Then the update, as ever: Team A's 1.1.0.
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); err != nil {
		t.Fatal(err)
	}
	if rec, _ := ReadReceipt("p"); rec.Version != "1.1.0" || rec.URL != a.url || readFile(t, filepath.Join(pdir, "index.tsx")) != "v2" || readFile(t, data) != `{"notes":1}` {
		t.Errorf("updated to %+v", rec)
	}

	// Never of a link, a plugin of the user's own, or one whose registry was
	// removed; nor when the installed version is no longer in the cache.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "plugin.json"), []byte(manifest("Q", "1.0.0", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	qdir := filepath.Join(Dir(), "q")
	if err := os.Rename(qdir, qdir+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, qdir); err != nil {
		t.Skip("no symlinks here")
	}
	if _, err := r.Changes(t.Context(), "q"); !isConflict(err) {
		t.Errorf("a linked folder has changes to discard: %v", err)
	}
	if err := os.Remove(qdir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(qdir+".real", qdir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(qdir, "index.tsx"), []byte("q edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cacheGit(t, va.ID, "update-ref", "-d", installedRef("q")); err != nil {
		t.Fatal(err)
	}
	if err := cacheGit(t, va.ID, "gc", "--quiet", "--prune=now"); err != nil {
		t.Fatal(err)
	}
	if cacheGit(t, va.ID, "cat-file", "-e", first.Commit+"^{commit}") == nil {
		t.Fatal("the cache still has the first commit")
	}
	if _, err := r.Changes(t.Context(), "q"); err == nil || !strings.Contains(err.Error(), "no longer in Fleet's copy") {
		t.Errorf("q without its version in the cache: %v", err)
	}
	if readFile(t, filepath.Join(qdir, "index.tsx")) != "q edited" {
		t.Error("q was changed")
	}
	mine := filepath.Join(Dir(), "mine")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mine, "plugin.json"), []byte(manifest("Mine", "1.0.0", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Changes(t.Context(), "mine"); !isConflict(err) {
		t.Errorf("a plugin of the user's own: %v", err)
	}
	if err := os.WriteFile(filepath.Join(Dir(), "s", "index.tsx"), []byte("s edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(vb.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Changes(t.Context(), "s"); !isConflict(err) {
		t.Errorf("of a removed registry: %v", err)
	}
	if _, err := r.Changes(t.Context(), "../p"); err == nil {
		t.Error("took a path for an id")
	}
}

// A discard is of what the user confirmed, or of nothing: not of the same
// commit installed again, nor of a copy of the folder, nor of one with a link
// in it; and what it moves to the trash must still be that, into a trash that
// is a folder, with nothing put over a folder that appeared meanwhile.
func TestDiscardIsOfWhatWasConfirmed(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1")))
	r := newRegistries()
	va := add(t, r, a, "")
	install(t, r, va, "p")
	pdir := filepath.Join(Dir(), "p")
	index := filepath.Join(pdir, "index.tsx")
	edit := func(body string) {
		t.Helper()
		if err := os.WriteFile(index, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	confirm := func() LocalChanges {
		t.Helper()
		c, err := r.Changes(t.Context(), "p")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	refused := func(what string, c LocalChanges, want string) {
		t.Helper()
		_, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token})
		if err == nil {
			t.Fatalf("%s: discarded", what)
		}
		t.Logf("%s: %v", what, err)
		if got := readFile(t, index); got != want {
			t.Fatalf("%s: the folder changed: %q", what, got)
		}
	}
	edit("mine")

	// Installed again, of the same commit: another receipt.
	c := confirm()
	editReceipt(t, "p", func(m map[string]any) { m["installedAt"] = "2000-01-01T00:00:00Z" })
	refused("another install of the same commit", c, "mine")

	// A copy of the folder, of the same content, in its place.
	c = confirm()
	if err := os.Rename(pdir, pdir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(pdir, os.DirFS(pdir+".moved")); err != nil {
		t.Fatal(err)
	}
	refused("a copy of the folder", c, "mine")
	if err := os.RemoveAll(pdir + ".moved"); err != nil {
		t.Fatal(err)
	}

	// A link in it: neither offered nor done.
	c = confirm()
	if err := os.Symlink(t.TempDir(), filepath.Join(pdir, "elsewhere")); err != nil {
		t.Skip("no symlinks here")
	}
	if v := installed(t, r, "p"); v.Local != LocalLink || !strings.Contains(v.LocalWhy, "elsewhere is a link") {
		t.Errorf("with a link in it: %s %q", v.Local, v.LocalWhy)
	}
	if _, err := r.Changes(t.Context(), "p"); !isConflict(err) {
		t.Errorf("offered to discard a folder with a link in it: %v", err)
	}
	refused("a link added after the confirmation", c, "mine")
	if err := os.Remove(filepath.Join(pdir, "elsewhere")); err != nil {
		t.Fatal(err)
	}

	// What reached the trash changed on its way: it goes back.
	c = confirm()
	afterTrash = func(trash string) {
		_ = os.WriteFile(filepath.Join(trash, "index.tsx"), []byte("changed on its way"), 0o644)
	}
	refused("a folder that changed in the trash", c, "changed on its way")
	afterTrash = func(string) {}
	if rec, _ := ReadReceipt("p"); rec.Version != "1.0.0" {
		t.Errorf("receipt: %+v", rec)
	}

	// A folder that appeared where it was: nothing is put over it.
	edit("mine")
	c = confirm()
	var moved string
	afterTrash = func(trash string) {
		// Empty: a rename over it would work, where renames replace one.
		moved = trash
		_ = os.Mkdir(pdir, 0o755)
	}
	_, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token})
	afterTrash = func(string) {}
	if entries, _ := os.ReadDir(pdir); err == nil || len(entries) != 0 || readFile(t, filepath.Join(moved, "index.tsx")) != "mine" {
		t.Fatalf("over a folder that appeared: %v, %v", err, entries)
	}
	if err := os.RemoveAll(pdir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, pdir); err != nil {
		t.Fatal(err)
	}

	// A trash that is a link takes nothing.
	c = confirm()
	trash := filepath.Join(Dir(), ".trash")
	outside := t.TempDir()
	if err := os.RemoveAll(trash); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, trash); err != nil {
		t.Fatal(err)
	}
	refused("into a trash that is a link", c, "mine")
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("moved into the link's target: %v", entries)
	}
	if err := os.Remove(trash); err != nil {
		t.Fatal(err)
	}

	// As confirmed, once.
	c = confirm()
	if _, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token}); err != nil {
		t.Fatal(err)
	}
	if readFile(t, index) != "v1" {
		t.Error("not discarded")
	}
	edit("mine again")
	if _, err := r.Discard(t.Context(), Discard{Plugin: "p", Token: c.Token}); !isConflict(err) {
		t.Errorf("a confirmation used twice: %v", err)
	}
}

// An update refused for a change the window was not told of tells it.
func TestRefusalIsPublished(t *testing.T) {
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1")))
	r := newRegistries()
	va := add(t, r, a, "")
	install(t, r, va, "p")
	a.commit(plugin("p", "P", "1.1.0", 1, "v2"))
	r.Check(t.Context())
	v := installed(t, r, "p")
	var last RegistrySnapshot
	r.Changed = func(s RegistrySnapshot) { last = s }
	if err := os.WriteFile(filepath.Join(Dir(), "p", ".env"), []byte("TOKEN=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(t.Context(), "p", v.Update.Commit, v.Update.Content); !isConflict(err) {
		t.Fatalf("updated over a hidden file: %v", err)
	}
	if got := last.Installed["p"]; got.Local != LocalChanged || got.LocalWhy != ".env was added" {
		t.Errorf("told %+v", got)
	}
	// Undone, unseen: asking to discard it tells the window it is clean.
	if err := os.Remove(filepath.Join(Dir(), "p", ".env")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Changes(t.Context(), "p"); !isConflict(err) {
		t.Fatalf("offered to discard nothing: %v", err)
	}
	if got := last.Installed["p"]; got.Local != LocalClean || got.Update.State != "available" {
		t.Errorf("after the refused discard, told %+v", got)
	}
}

// Whether a file runs is a change, where it can be one: of a new install, by
// its receipt; of an old one, by the commit pinned for it.
func TestExecutableBit(t *testing.T) {
	if !execMatters {
		t.Skip("no executable bit here")
	}
	gitHome(t)
	a := newSource(t, "main")
	a.commit(merge(map[string]string{".fleet/registry.json": registryJSON("Team A")}, plugin("p", "P", "1.0.0", 1, "v1"), map[string]string{".fleet/plugins/p/run.sh": "#!/bin/sh\n"}))
	a.git("update-index", "--chmod=+x", ".fleet/plugins/p/run.sh")
	a.git("commit", "--quiet", "-m", "runs")
	r := newRegistries()
	va := add(t, r, a, "")
	rec := install(t, r, va, "p")
	if rec.Modes["run.sh"] != "755" || rec.Modes["index.tsx"] != "644" {
		t.Fatalf("modes %v", rec.Modes)
	}
	run := filepath.Join(Dir(), "p", "run.sh")
	if st, err := os.Stat(run); err != nil || st.Mode()&0o100 == 0 {
		t.Fatalf("installed %v: %v", st.Mode(), err)
	}
	if v := installed(t, r, "p"); v.Local != LocalClean {
		t.Fatalf("as installed: %s %s", v.Local, v.LocalWhy)
	}
	if err := os.Chmod(run, 0o644); err != nil {
		t.Fatal(err)
	}
	if v := installed(t, r, "p"); v.Local != LocalChanged || v.LocalWhy != "run.sh mode was changed" {
		t.Errorf("made not to run: %s %q", v.Local, v.LocalWhy)
	}
	// A receipt of before modes: the pinned commit tells.
	editReceipt(t, "p", func(m map[string]any) { delete(m, "modes") })
	if old, ok := ReadReceipt("p"); !ok || old.Modes != nil {
		t.Fatalf("the receipt without modes: %+v %v", old, ok)
	}
	if v := installed(t, r, "p"); v.Local != LocalChanged || v.LocalWhy != "run.sh mode was changed" {
		t.Errorf("of an old receipt, made not to run: %s %q", v.Local, v.LocalWhy)
	}
	if err := os.Chmod(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if v := installed(t, r, "p"); v.Local != LocalClean {
		t.Errorf("of an old receipt, as installed: %s %q", v.Local, v.LocalWhy)
	}
}
