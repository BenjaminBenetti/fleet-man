//go:build linux

package projectsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/sharesync"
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

// A fresh checkout beside a populated old shared file seeds the project
// from it and installs it as a regular file.
func TestMissingLeafWithPopulatedLegacy(t *testing.T) {
	f := makeFixture(t)
	historical := []byte(`{"enabledMcpjsonServers":["old"]}`)
	must(t, os.WriteFile(f.backing, historical, 0600))
	first := f.inspect(t)
	if first.Kind != "missing" || !bytes.Equal(first.Legacy, historical) {
		t.Fatal(first.Kind, string(first.Legacy))
	}
	next, err := Next(first, Revision{Data: []byte("{}")}, nil, merge)
	must(t, err)
	if next.Number != 1 || !bytes.Equal(next.Data, historical) {
		t.Fatal("a fresh checkout did not seed the project from the old shared file", next)
	}
	if reply := f.call(t, Request{Expect: first.Fingerprint(), Data: next.Data, Revision: next.Number}); reply.Problem != "" {
		t.Fatal(reply.Problem)
	}
	managed := f.inspect(t)
	if managed.Kind != "regular" || !bytes.Equal(managed.Data, historical) || managed.Common != (Common{Scope: first.Scope, Revision: 1, Digest: Hash(historical)}) || managed.Legacy != nil {
		t.Fatalf("fresh checkout did not acknowledge the seed: %+v", managed)
	}
	if got, err := os.ReadFile(f.backing); err != nil || !bytes.Equal(got, historical) {
		t.Fatal("the old shared file changed", err)
	}
}

// An instance from before project sync links to the fleet's old shared
// file: its first contact adopts that file and installs a regular one.
func TestLegacyLinkJoins(t *testing.T) {
	f := makeFixture(t)
	data := []byte(`{"disabledMcpjsonServers":["fixture-no"],"nested":{"extra":true}}`)
	must(t, os.WriteFile(f.backing, data, 0600))
	local := filepath.Join(f.ws, leaf)
	must(t, os.Symlink(f.backing, local))
	s := f.inspect(t)
	if s.Kind != "legacy" || !bytes.Equal(s.Data, data) || !bytes.Equal(s.Legacy, data) {
		t.Fatal(s.Kind, string(s.Data), string(s.Legacy))
	}
	next, err := Next(s, Revision{Data: []byte("{}")}, nil, merge)
	must(t, err)
	if next.Number != 1 || !bytes.Equal(next.Data, data) {
		t.Fatal(next)
	}
	if r := f.call(t, Request{Expect: s.Fingerprint(), Data: next.Data, Revision: 1}); r.Problem != "" {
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
	before := f.inspect(t)
	if before.Legacy != nil || before.Common.Revision != 1 {
		t.Fatalf("a bound checkout read the old file again: %+v", before)
	}
	must(t, os.WriteFile(local, []byte(`{"new":true}`), 0600))
	if got := f.call(t, Request{Expect: before.Fingerprint(), Data: []byte("{}")}); got.Problem != ErrChanged.Error() {
		t.Fatal(got.Problem)
	}
	got, err := os.ReadFile(local)
	must(t, err)
	if string(got) != `{"new":true}` {
		t.Fatal("stale pull overwrote a new edit")
	}
	// The repository's MCP declarations do not split the project.
	must(t, os.WriteFile(filepath.Join(f.ws, ".mcp.json"), []byte(`{"mcpServers":{"fixture-no":{}}}`), 0600))
	if got := f.inspect(t); got.Scope != before.Scope || got.Common != before.Common {
		t.Fatal("a declaration change moved the checkout to another scope", got)
	}
}

func merge(base, current, incoming []byte) ([]byte, error) {
	return sharesync.MergeJSON3(base, current, incoming)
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
				if next, err := Next(s, Revision{Data: []byte("{}")}, nil, merge); err != nil || !bytes.Equal(next.Data, s.Data) {
					t.Fatal(next, err)
				}
				// The fleet's old shared file merges into a first checkout's own.
				must(t, os.WriteFile(f.backing, []byte(`{"enabledMcpjsonServers":["fixture-yes"]}`), 0600))
				next, err := Next(f.inspect(t), Revision{Data: []byte("{}")}, nil, merge)
				if err != nil || next.Number != 1 || string(next.Data) != `{"enabledMcpjsonServers":["fixture-yes"],"disabledMcpjsonServers":["fixture-no"]}` {
					t.Fatal(string(next.Data), err)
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
	if first != Hash([]byte(f.project+"\x00"+rootCommit+"\x00.")) {
		t.Fatal("scope is not the project, its first commit and the workspace")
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
	// Every branch and declaration of the project shares its settings.
	must(t, os.WriteFile(filepath.Join(f.ws, ".mcp.json"), []byte(`{"mcpServers":{"fixture":{"command":"first"}}}`), 0600))
	f.git(t, "add", ".mcp.json")
	f.git(t, "commit", "-qm", "declare")
	if scope(f) != first {
		t.Fatal("a new commit or declaration moved the scope")
	}
}

func TestResetAndStaleSeed(t *testing.T) {
	head := Revision{Number: 4, Data: []byte(`{"disabledMcpjsonServers":["fixture"]}`)}
	scope := Hash([]byte("scope"))
	base := Common{Scope: scope, Revision: 4, Digest: Hash(head.Data)}
	for _, kind := range []string{"regular", "missing"} {
		reset, err := Next(Snapshot{Scope: scope, Common: base, Kind: kind, Data: []byte("{}")}, head, head.Data, merge)
		must(t, err)
		if reset.Number != 5 || string(reset.Data) != "{}" {
			t.Fatal(reset)
		}
		unchanged := Snapshot{Scope: scope, Common: base, Kind: "regular", Data: head.Data}
		got, err := Next(unchanged, reset, head.Data, merge)
		must(t, err)
		if !bytes.Equal(got.Data, reset.Data) {
			t.Fatal("stale sibling revived reset")
		}
	}
	// A removal made on an old revision loses to the newer settings.
	stale := Snapshot{Scope: scope, Common: Common{Scope: scope, Revision: 3, Digest: Hash([]byte(`{"a":1}`))}, Kind: "missing", Data: []byte("{}")}
	if got, err := Next(stale, head, nil, merge); err != nil || got.Number != head.Number {
		t.Fatal(got, err)
	}
}

// Nothing waits for review: changes made at once on two checkouts merge.
func TestConcurrentChangesMerge(t *testing.T) {
	scope := Hash([]byte("scope"))
	base := []byte(`{"permissions":{"allow":["Bash(ls)"]}}`)
	common := Common{Scope: scope, Revision: 2, Digest: Hash(base)}
	head := Revision{Number: 3, Data: []byte(`{"permissions":{"allow":["Bash(ls)","Bash(make)"]}}`)}
	mine := Snapshot{Scope: scope, Common: common, Kind: "regular", Data: []byte(`{"permissions":{"allow":["Bash(go test)"]}}`)}
	next, err := Next(mine, head, base, merge)
	must(t, err)
	if next.Number != 4 || string(next.Data) != `{"permissions":{"allow":["Bash(make)","Bash(go test)"]}}` {
		t.Fatal(next.Number, string(next.Data))
	}
	// Without the base, what either has is kept.
	next, err = Next(mine, head, nil, merge)
	must(t, err)
	if string(next.Data) != `{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)"]}}` {
		t.Fatal(string(next.Data))
	}
	// A daemon that lost revisions the checkout saw keeps what it has.
	mine.Common = Common{Scope: scope, Revision: 9, Digest: Hash(mine.Data)}
	next, err = Next(mine, head, nil, merge)
	must(t, err)
	if next.Number != 10 || !bytes.Contains(next.Data, []byte("go test")) || !bytes.Contains(next.Data, []byte("make")) {
		t.Fatal(next.Number, string(next.Data))
	}
}

// A checkout's first contact: a fresh one takes the project's settings, one
// with its own file merges it in, and the old shared file seeds a new project
// only.
func TestFirstContact(t *testing.T) {
	scope := Hash([]byte("scope"))
	legacy := []byte(`{"permissions":{"allow":["Bash(old)"]}}`)
	head := Revision{Number: 2, Data: []byte(`{"permissions":{"allow":["Bash(new)"]}}`)}
	seed := Revision{Data: []byte("{}")}
	for _, tc := range []struct {
		name   string
		s      Snapshot
		head   Revision
		number uint64
		want   string
	}{
		{"fresh, new project", Snapshot{Kind: "missing", Data: []byte("{}")}, seed, 0, "{}"},
		{"fresh, old shared file", Snapshot{Kind: "missing", Data: []byte("{}"), Legacy: legacy}, seed, 1, string(legacy)},
		{"fresh, project exists", Snapshot{Kind: "missing", Data: []byte("{}"), Legacy: legacy}, head, 2, string(head.Data)},
		{"own file, project exists", Snapshot{Kind: "regular", Data: []byte(`{"permissions":{"allow":["Bash(mine)"]}}`), Legacy: legacy}, head, 3, `{"permissions":{"allow":["Bash(new)","Bash(mine)"]}}`},
		{"empty file, project exists", Snapshot{Kind: "regular", Data: []byte("{}")}, head, 2, string(head.Data)},
		{"old link, project exists", Snapshot{Kind: "legacy", Data: legacy, Legacy: legacy}, head, 3, `{"permissions":{"allow":["Bash(new)","Bash(old)"]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.s.Scope = scope
			next, err := Next(tc.s, tc.head, nil, merge)
			if err != nil || next.Number != tc.number || string(next.Data) != tc.want {
				t.Fatalf("%d %s, %v", next.Number, next.Data, err)
			}
		})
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
	if err := install(c, s, []byte(`{"other":true}`)); err != ErrChanged {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(got, changed) {
		t.Fatal("displaced rejection did not retain the active pathname")
	}
	// The next pass keeps the swap in the Git directory and goes on.
	if r := f.call(t, Request{}); r.Problem != "" || r.Snapshot == nil || !bytes.Equal(r.Snapshot.Data, changed) {
		t.Fatal("the swap held sync", r)
	}
	if _, err := os.Lstat(filepath.Join(f.ws, ".claude/.fleet-settings-swap")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("swap left in place", err)
	}
	kept, err := os.ReadFile(filepath.Join(f.ws, receiptPrefix+"swap-"+Hash([]byte(`{"other":true}`))+".json"))
	must(t, err)
	if string(kept) != `{"other":true}` {
		t.Fatal("swap not kept", string(kept))
	}
}
