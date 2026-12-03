//go:build linux

package projectsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type fixture struct{ ws, backing, project string }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func makeFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	f := fixture{t.TempDir(), filepath.Join(t.TempDir(), "claude-settings.local.json"), Hash([]byte("fixture fleet"))}
	must(t, os.WriteFile(f.backing, []byte("{}"), 0600))
	f.git(t, "init", "-q")
	must(t, os.Mkdir(filepath.Join(f.ws, ".claude"), 0700))
	must(t, os.WriteFile(filepath.Join(f.ws, ".claude/settings.json"), []byte("{}"), 0600))
	f.git(t, "add", ".")
	f.git(t, "commit", "-qm", "fixture")
	return f
}

func (f fixture) git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=fixture", "-c", "user.email=fixture@localhost"}, args...)...)
	cmd.Dir = f.ws
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func (f fixture) call(t *testing.T, req Request) Reply {
	t.Helper()
	req.Project = f.project
	raw, err := json.Marshal(req)
	must(t, err)
	var out bytes.Buffer
	must(t, ServeCheckout(context.Background(), bytes.NewReader(raw), &out, f.ws, f.backing))
	var reply Reply
	must(t, json.Unmarshal(out.Bytes(), &reply))
	return reply
}

func (f fixture) inspect(t *testing.T) Snapshot {
	t.Helper()
	reply := f.call(t, Request{})
	if reply.Snapshot == nil {
		t.Fatal(reply.Problem)
	}
	return *reply.Snapshot
}

func TestMissingLeafWithPopulatedLegacy(t *testing.T) {
	f := makeFixture(t)
	historical := []byte(`{"enabledMcpjsonServers":["old"]}`)
	must(t, os.WriteFile(f.backing, historical, 0600))
	first := f.inspect(t)
	head := Revision{Data: []byte("{}")}
	next, err := Next(first, head)
	must(t, err)
	if next.Number != 0 || !bytes.Equal(next.Data, head.Data) {
		t.Fatal("a fresh checkout must leave the project unseeded for a reviewed import")
	}
	if reply := f.call(t, Request{Expect: first.Fingerprint(), Data: next.Data, Revision: next.Number}); reply.Problem != "" {
		t.Fatal(reply.Problem)
	}
	managed := f.inspect(t)
	if managed.Kind != "regular" || !bytes.Equal(managed.Data, head.Data) || managed.Common != (Common{Scope: first.Scope, Digest: Hash(head.Data)}) {
		t.Fatal("fresh checkout did not acknowledge the empty project seed")
	}
}

func TestMigrateAndPreserve(t *testing.T) {
	f := makeFixture(t)
	data := []byte(`{"disabledMcpjsonServers":["fixture-no"],"nested":{"extra":true}}`)
	must(t, os.WriteFile(f.backing, data, 0600))
	local := filepath.Join(f.ws, leaf)
	must(t, os.Symlink(f.backing, local))
	s := f.inspect(t)
	if s.Kind != "legacy" {
		t.Fatal(s.Kind)
	}
	if _, err := Next(s, Revision{Data: []byte("{}")}); err != ErrLegacy {
		t.Fatal("automatic adoption of unscoped legacy choices", err)
	}
	r := f.call(t, Request{Expect: s.Fingerprint(), Data: s.Data, Detach: true})
	if r.Problem != "" {
		t.Fatal(r.Problem)
	}
	for _, name := range []string{local, f.backing} {
		info, err := os.Lstat(name)
		must(t, err)
		got, err := os.ReadFile(name)
		must(t, err)
		if !info.Mode().IsRegular() || !bytes.Equal(got, data) {
			t.Fatal("migration lost file or content")
		}
	}
	info, err := os.Stat(local)
	must(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	// One deliberate import establishes scope without changing the old
	// file or distributing an ambiguous grant.
	f.inspect(t)
	pending, err := filepath.Glob(filepath.Join(f.ws, receiptPrefix+"*.json.pending"))
	must(t, err)
	if len(pending) != 1 {
		t.Fatal(pending)
	}
	must(t, os.Rename(pending[0], pending[0][:len(pending[0])-len(".pending")]+".reviewed"))
	reviewed := f.inspect(t)
	next, err := Next(reviewed, Revision{Data: []byte("{}")})
	must(t, err)
	if next.Number != 1 || !bytes.Equal(next.Data, data) {
		t.Fatal(next)
	}
	if _, err := Next(reviewed, Revision{Number: 1, Data: []byte("{}")}); err != ErrConflict {
		t.Fatal("a reviewed historical file replaced an established project reset", err)
	}
	if reply := f.call(t, Request{Expect: reviewed.Fingerprint(), Data: data, Revision: 1}); reply.Problem != "" {
		t.Fatal(reply.Problem)
	}
	before := f.inspect(t)
	must(t, os.WriteFile(local, []byte(`{"new":true}`), 0600))
	if got := f.call(t, Request{Expect: before.Fingerprint(), Data: []byte("{}")}); got.Problem != ErrChanged.Error() {
		t.Fatal(got.Problem)
	}
	got, err := os.ReadFile(local)
	must(t, err)
	if string(got) != `{"new":true}` {
		t.Fatal("stale pull overwrote a new edit")
	}
	must(t, os.WriteFile(filepath.Join(f.ws, ".mcp.json"), []byte(`{"mcpServers":{"fixture-no":{}}}`), 0600))
	if got := f.call(t, Request{}); got.Problem != ErrScope.Error() {
		t.Fatal("declaration change should hold", got)
	}
}

func TestHeldPaths(t *testing.T) {
	for _, scenario := range []string{"tracked", "staged removal", "foreign link", "parent link", "legacy backing link", "hardlink", "invalid", "oversize", "read only", "untracked workaround", "unrelated launch", "external gitdir"} {
		t.Run(scenario, func(t *testing.T) {
			f := makeFixture(t)
			local := filepath.Join(f.ws, leaf)
			want := ErrPath
			switch scenario {
			case "tracked", "staged removal":
				must(t, os.WriteFile(local, []byte("{}"), 0600))
				f.git(t, "add", "-f", leaf)
				if scenario == "staged removal" {
					f.git(t, "commit", "-qm", "tracked settings")
					f.git(t, "rm", "-q", "--cached", leaf)
				}
			case "foreign link":
				must(t, os.Symlink("settings.json", local))
			case "parent link":
				must(t, os.Rename(filepath.Join(f.ws, ".claude"), filepath.Join(f.ws, "other")))
				must(t, os.Symlink("other", filepath.Join(f.ws, ".claude")))
			case "legacy backing link":
				must(t, os.Rename(f.backing, f.backing+".old"))
				must(t, os.Symlink(f.backing+".old", f.backing))
				must(t, os.Symlink(f.backing, local))
				want = ErrLegacy
			case "hardlink":
				must(t, os.Link(filepath.Join(f.ws, ".claude/settings.json"), local))
			case "invalid":
				must(t, os.WriteFile(local, []byte(`{"partial":`), 0600))
				want = ErrJSON
			case "oversize":
				must(t, os.WriteFile(local, bytes.Repeat([]byte("x"), MaxDocument+1), 0600))
				want = ErrJSON
			case "read only":
				if os.Getuid() == 0 {
					t.Skip("root bypasses mode checks")
				}
				must(t, os.Chmod(filepath.Dir(local), 0500))
				t.Cleanup(func() { _ = os.Chmod(filepath.Dir(local), 0700) })
				want = ErrIgnore
			case "untracked workaround":
				must(t, os.WriteFile(local, []byte(`{"disabledMcpjsonServers":["fixture-no"]}`), 0600))
				s := f.inspect(t)
				if next, err := Next(s, Revision{Data: []byte("{}")}); err != nil || !bytes.Equal(next.Data, s.Data) {
					t.Fatal(next, err)
				}
				must(t, os.WriteFile(f.backing, []byte(`{"enabledMcpjsonServers":["fixture-no"]}`), 0600))
				if _, err := Next(f.inspect(t), Revision{Data: []byte("{}")}); !errors.Is(err, ErrLegacy) {
					t.Fatal(err)
				}
				return
			case "unrelated launch":
				f.ws = t.TempDir()
				want = ErrScope
			case "external gitdir":
				f.git(t, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "worktree"))
				must(t, os.Rename(filepath.Join(f.ws, ".git"), filepath.Join(f.ws, "metadata")))
				must(t, os.WriteFile(filepath.Join(f.ws, ".git"), []byte("gitdir: metadata\n"), 0600))
				want = ErrScope
			}
			if got := f.call(t, Request{}); got.Problem != want.Error() {
				t.Fatalf("got %q want %v", got.Problem, want)
			}
		})
	}
}

func TestProjectScope(t *testing.T) {
	scope := func(f fixture) string {
		t.Helper()
		c, err := openCheckout(context.Background(), f.ws, nil)
		must(t, err)
		defer c.tree.Close()
		s, err := c.scope(context.Background(), f.project)
		must(t, err)
		return s
	}
	f := makeFixture(t)
	first := scope(f)
	rootCommit, err := git(context.Background(), f.ws, "rev-parse", "HEAD")
	must(t, err)
	if first != Hash([]byte(f.project+"\x00"+rootCommit+"\x00.\x00absent")) {
		t.Fatal("ordinary root lost its established revision namespace")
	}
	f.project = Hash([]byte("second fleet"))
	if scope(f) == first {
		t.Fatal("cross-fleet scope")
	}
	f.project = Hash([]byte("fixture fleet"))
	other := filepath.Join(f.ws, "sub", "custom workspace")
	must(t, os.MkdirAll(other, 0700))
	nested := f
	nested.ws = other
	oldNested := Hash([]byte(f.project + "\x00" + rootCommit + "\x00sub/custom workspace\x00absent\x00absent\x00absent"))
	if got := scope(nested); got == first || got == oldNested {
		t.Fatal("nested launch shared root-launch or historical launch-local approvals")
	}
	must(t, os.WriteFile(filepath.Join(f.ws, ".mcp.json"), []byte(`{"mcpServers":{"fixture":{"command":"first"}}}`), 0600))
	first = scope(f)
	must(t, os.WriteFile(filepath.Join(f.ws, ".mcp.json"), []byte(`{"mcpServers":{"fixture":{"command":"second"}}}`), 0600))
	if scope(f) == first {
		t.Fatal("same short name shared decisions across different declarations")
	}
}

func TestResetAndStaleSeed(t *testing.T) {
	head := Revision{Number: 4, Data: []byte(`{"disabledMcpjsonServers":["fixture"]}`)}
	scope := Hash([]byte("scope"))
	base := Common{Scope: scope, Revision: 4, Digest: Hash(head.Data)}
	for _, kind := range []string{"regular", "missing"} {
		reset, err := Next(Snapshot{Scope: scope, Common: base, Kind: kind, Data: []byte("{}")}, head)
		must(t, err)
		if reset.Number != 5 || string(reset.Data) != "{}" {
			t.Fatal(reset)
		}
		unchanged := Snapshot{Scope: scope, Common: base, Kind: "regular", Data: head.Data}
		got, err := Next(unchanged, reset)
		must(t, err)
		if !bytes.Equal(got.Data, reset.Data) {
			t.Fatal("stale sibling revived reset")
		}
		unchanged.Common = Common{}
		if _, err := Next(unchanged, reset); err != ErrConflict {
			t.Fatal("unbased local revived reset", err)
		}
	}
}

func TestDeletionOfVirginSeedIsDurable(t *testing.T) {
	seed := Revision{Data: []byte("{}")}
	scope := Hash([]byte("scope"))
	s := Snapshot{Kind: "missing", Data: seed.Data, Scope: scope, Common: Common{Scope: scope, Digest: Hash(seed.Data)}}
	reset, err := Next(s, seed)
	must(t, err)
	if reset.Number != 1 || !bytes.Equal(reset.Data, seed.Data) {
		t.Fatal(reset)
	}
	s.Kind = "regular"
	s.Common = Common{}
	s.Data = []byte(`{"enabledMcpjsonServers":["old"]}`)
	if _, err := Next(s, reset); err != ErrConflict {
		t.Fatal("an unbased old file replaced a reset", err)
	}
}

func TestExchangeRetainsRacingSave(t *testing.T) {
	f := makeFixture(t)
	path := filepath.Join(f.ws, leaf)
	must(t, os.WriteFile(path, []byte("{}"), 0600))
	c, err := openCheckout(context.Background(), f.ws, nil)
	must(t, err)
	defer c.tree.Close()
	s, err := c.inspect(context.Background(), f.project, f.backing)
	must(t, err)
	// The writer wins the final pathname race after the compare-and-install
	// request checked its precondition. The exchange must retain that inode.
	changed := []byte(`{"disabledMcpjsonServers":["last-writer"]}`)
	must(t, os.WriteFile(path+".new", changed, 0600))
	must(t, os.Rename(path+".new", path))
	if err := install(c, s, []byte(`{"other":true}`)); err != ErrConflict {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(got, changed) {
		t.Fatal("displaced rejection did not retain the active pathname")
	}
	if r := f.call(t, Request{}); r.Problem != ErrConflict.Error() {
		t.Fatal("recovery copy did not hold sync", r)
	}
}
