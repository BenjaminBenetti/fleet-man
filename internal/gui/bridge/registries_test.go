package bridge

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
)

// gitSource makes a registry's repository on this machine.
func gitSource(t *testing.T) (dir string, commit func(files map[string]string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir = t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "--quiet", "--initial-branch=main")
	return dir, func(files map[string]string) {
		t.Helper()
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run("add", "-A")
		run("commit", "--quiet", "-m", "change")
	}
}

// The window adds a registry, installs from it and updates what it installed,
// and is told of each step.
func TestRegistryMethods(t *testing.T) {
	startDaemon(t)
	dir, commit := gitSource(t)
	pluginFiles := func(version, body string) map[string]string {
		return map[string]string{
			".fleet/plugins/hello/plugin.json": `{"name": "Hello", "version": "` + version + `", "api": 1}`,
			".fleet/plugins/hello/index.tsx":   body,
		}
	}
	commit(map[string]string{".fleet/registry.json": `{"formatVersion": 1, "name": "Team"}`})
	commit(pluginFiles("1.0.0", "export default () => 'one';"))
	b, url := startBridge(t)
	c := dial(t, b, url)
	snapshot := func() plugins.RegistrySnapshot {
		t.Helper()
		raw, werr := c.call("registries.get", nil)
		if werr != nil {
			t.Fatal(werr)
		}
		var s plugins.RegistrySnapshot
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := snapshot(); len(s.Registries) != 0 || len(s.Installed) != 0 {
		t.Fatalf("to start with: %+v", s)
	}
	for _, bad := range []string{"https://user:token@example.com/x.git", "ext::sh -c id", "-oProxyCommand=x"} {
		if _, werr := c.call("registries.add", map[string]any{"url": bad}); werr == nil {
			t.Errorf("added %q", bad)
		}
	}
	if _, werr := c.call("registries.add", map[string]any{"url": "file://" + dir}); werr != nil {
		t.Fatal(werr)
	}
	// A window that comes later is told, too.
	pushed := dial(t, b, url).push("registries", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"name":"Team"`) })
	var s plugins.RegistrySnapshot
	if err := json.Unmarshal(pushed, &s); err != nil || len(s.Registries) != 1 || len(s.Registries[0].Plugins) != 1 {
		t.Fatalf("pushed %s: %v", pushed, err)
	}
	reg := s.Registries[0]
	hello := reg.Plugins[0]
	if hello.ID != "hello" || hello.Version != "1.0.0" || hello.State != plugins.EntryOK || reg.Trusted {
		t.Errorf("listed %+v of %+v", hello, reg)
	}
	install := map[string]any{"registry": reg.ID, "plugin": "hello", "commit": reg.Commit, "content": hello.Content}
	if _, werr := c.call("registries.install", install); werr == nil || !strings.Contains(werr.Message, "trust") {
		t.Errorf("installed without trust: %v", werr)
	}
	install["trust"] = true
	if _, werr := c.call("registries.install", install); werr != nil {
		t.Fatal(werr)
	}
	if p, err := plugins.Find("hello"); err != nil || p.Version != "1.0.0" {
		t.Fatalf("installed %+v, %v", p, err)
	}
	if v := snapshot().Installed["hello"]; v.Registry != reg.ID || v.Update.State != plugins.UpdateCurrent {
		t.Errorf("installed %+v", v)
	}

	commit(pluginFiles("1.1.0", "export default () => 'two';"))
	if _, werr := c.call("registries.refresh", map[string]any{"id": reg.ID}); werr != nil {
		t.Fatal(werr)
	}
	v := snapshot().Installed["hello"]
	if v.Update.State != plugins.UpdateAvailable || v.Update.Version != "1.1.0" {
		t.Fatalf("after 1.1.0: %+v", v.Update)
	}
	if _, werr := c.call("registries.update", map[string]any{"plugin": "hello", "commit": v.Update.Commit, "content": v.Update.Content}); werr != nil {
		t.Fatal(werr)
	}
	if p, _ := plugins.Find("hello"); p.Version != "1.1.0" {
		t.Errorf("updated to %s", p.Version)
	}
	// check answers at once; nothing is looked at here, as the bridge's
	// services are not running.
	if _, werr := c.call("registries.check", nil); werr != nil {
		t.Error(werr)
	}

	// Edited by hand: discarding the edit, as confirmed, puts back 1.1.0.
	index, _ := filepath.Abs(filepath.Join(plugins.Dir(), "hello", "index.tsx"))
	if err := os.WriteFile(index, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, werr := c.call("registries.changes", map[string]any{"plugin": "hello"})
	if werr != nil {
		t.Fatal(werr)
	}
	var ch plugins.LocalChanges
	if err := json.Unmarshal(raw, &ch); err != nil || ch.Version != "1.1.0" || ch.Edits == "" {
		t.Fatalf("changes %s: %v", raw, err)
	}
	discard := map[string]any{"plugin": "hello", "commit": ch.Commit, "content": ch.Content, "edits": "stale"}
	if _, werr := c.call("registries.discard", discard); werr == nil {
		t.Error("discarded what was not confirmed")
	}
	discard["edits"] = ch.Edits
	if _, werr := c.call("registries.discard", discard); werr != nil {
		t.Fatal(werr)
	}
	if b, _ := os.ReadFile(index); string(b) != "export default () => 'two';" {
		t.Errorf("after the discard: %q", b)
	}

	// Deleted in Settings → Plugins: it is no longer of the registry.
	if _, werr := c.call("plugins.remove", map[string]any{"id": "hello"}); werr != nil {
		t.Fatal(werr)
	}
	if _, ok := snapshot().Installed["hello"]; ok {
		t.Error("a deleted plugin is listed as installed")
	}
	if _, werr := c.call("registries.remove", map[string]any{"id": reg.ID}); werr != nil {
		t.Fatal(werr)
	}
	if s := snapshot(); len(s.Registries) != 0 {
		t.Errorf("left %+v", s.Registries)
	}
}
