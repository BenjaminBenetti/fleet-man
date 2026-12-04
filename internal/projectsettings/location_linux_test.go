//go:build linux

package projectsettings

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func nestedWorkspace(t *testing.T, root fixture) fixture {
	t.Helper()
	f := root
	f.ws = filepath.Join(root.ws, "packages/app")
	must(t, os.MkdirAll(f.ws, 0700))
	return f
}

func TestPreviousLaunchLocalStateHoldsRootSync(t *testing.T) {
	for _, kind := range []string{"detached denial", "empty seed", "legacy link", "foreign link", "tracked deletion", "swap", "receipt", "pending review"} {
		t.Run(kind, func(t *testing.T) {
			root := makeFixture(t)
			f := nestedWorkspace(t, root)
			must(t, os.Mkdir(filepath.Join(f.ws, ".claude"), 0700))
			denial := []byte(`{"disabledMcpjsonServers":["old"],"unknown":42}`)
			rootData := []byte(`{"enabledMcpjsonServers":["other"]}`)
			must(t, os.WriteFile(filepath.Join(root.ws, leaf), rootData, 0600))
			must(t, os.WriteFile(f.backing, denial, 0600))
			path, data := filepath.Join(f.ws, leaf), denial
			want := ErrLocation
			switch kind {
			case "empty seed":
				data = []byte("{}")
			case "legacy link":
				must(t, os.Symlink(f.backing, path))
			case "foreign link":
				must(t, os.Symlink("missing", path))
			case "tracked deletion":
				must(t, os.WriteFile(path, denial, 0600))
				f.git(t, "add", "-f", leaf)
				f.git(t, "commit", "-qm", "launch-local settings")
				f.git(t, "rm", "-q", "--cached", leaf)
				want = ErrPath
			case "swap":
				path = filepath.Join(f.ws, ".claude/.fleet-settings-swap")
			case "receipt", "pending review":
				path = filepath.Join(root.ws, markerFor("packages/app"))
				if kind == "pending review" {
					path += ".pending"
				}
			}
			isLink := strings.HasSuffix(kind, "link")
			if !isLink {
				must(t, os.WriteFile(path, data, 0600))
			}
			if got := f.call(t, Request{}); got.Problem != want.Error() || got.Snapshot != nil {
				t.Fatal(got)
			}
			for name, expected := range map[string][]byte{filepath.Join(root.ws, leaf): rootData, f.backing: denial, filepath.Join(root.ws, ".claude/settings.json"): []byte("{}")} {
				got, err := os.ReadFile(name)
				must(t, err)
				if !bytes.Equal(got, expected) {
					t.Fatalf("changed %s", name)
				}
			}
			if isLink {
				target, err := os.Readlink(path)
				must(t, err)
				if (kind == "legacy link" && target != f.backing) || (kind == "foreign link" && target != "missing") {
					t.Fatal("link changed")
				}
			} else {
				got, err := os.ReadFile(path)
				must(t, err)
				if !bytes.Equal(got, data) {
					t.Fatal("lost launch-local data")
				}
			}
			if _, err := os.Lstat(filepath.Join(root.ws, markerFor("."))); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("claimed a root with ambiguous history", err)
			}
		})
	}
}

func TestNestedRootWorkaroundAndRebinding(t *testing.T) {
	root := makeFixture(t)
	f := nestedWorkspace(t, root)
	data := []byte(`{"disabledMcpjsonServers":["fixture-no"],"unknown":true}`)
	must(t, os.WriteFile(filepath.Join(root.ws, leaf), data, 0600))
	must(t, os.Mkdir(filepath.Join(f.ws, ".claude"), 0700))
	hook := filepath.Join(f.ws, ".claude", "hook")
	must(t, os.WriteFile(hook, []byte("inert"), 0600))
	f.git(t, "add", ".claude/hook")
	f.git(t, "commit", "-qm", "neighbor")
	s := f.inspect(t)
	next, err := Next(s, Revision{Data: []byte("{}")}, nil, merge)
	must(t, err)
	if !bytes.Equal(next.Data, data) || s.Common.Scope != "" {
		t.Fatal("unlinked regular root was not preserved", next)
	}
	if reply := f.call(t, Request{Expect: s.Fingerprint(), Revision: next.Number, Data: data}); reply.Problem != "" {
		t.Fatal(reply)
	}
	for _, dir := range []string{root.ws, filepath.Dir(f.ws), f.ws} {
		path := filepath.Join(dir, ".mcp.json")
		must(t, os.WriteFile(path, []byte(`{"mcpServers":{"fixture-no":{}}}`), 0600))
		if got := f.inspect(t); got.Scope != s.Scope || got.Common.Revision != next.Number {
			t.Fatal("a declaration change moved the checkout", got)
		}
		must(t, os.Remove(path))
	}
	// Another workspace folder is another scope: the checkout meets it as a
	// first contact, its file kept, instead of being held.
	other := root.inspect(t)
	if other.Scope == s.Scope || other.Common != (Common{}) || other.Kind != "regular" || !bytes.Equal(other.Data, data) {
		t.Fatalf("rebinding: %+v", other)
	}
	if got := root.inspect(t); got.Scope != other.Scope {
		t.Fatal("the new binding did not hold", got)
	}
	got, err := os.ReadFile(hook)
	must(t, err)
	if string(got) != "inert" {
		t.Fatal("changed neighboring hook")
	}
}

// Two first contacts at once in one scope: one claims the checkout, the
// other tries again on the next pass.
func TestOnlyOneInitialClaim(t *testing.T) {
	f := makeFixture(t)
	ctx := context.Background()
	a, err := openCheckout(ctx, f.ws, nil)
	must(t, err)
	defer a.tree.Close()
	b, err := openCheckout(ctx, f.ws, nil)
	must(t, err)
	defer b.tree.Close()
	if _, err := a.inspect(ctx, f.project, f.backing); err != nil {
		t.Fatal(err)
	}
	if _, err := b.inspect(ctx, f.project, f.backing); err != ErrChanged {
		t.Fatal("second initial claim", err)
	}
	if reply := f.call(t, Request{}); reply.Problem != "" {
		t.Fatal("the next pass", reply)
	}
}

func TestNestedRootLocationGuards(t *testing.T) {
	for _, kind := range []string{"home root", "linked ancestor", "linked gitdir", "common gitdir", "Git override", "shallow", "root parent link", "root tracked removal", "root tracked swap"} {
		t.Run(kind, func(t *testing.T) {
			root := makeFixture(t)
			f := nestedWorkspace(t, root)
			want := ErrScope
			switch kind {
			case "home root":
				t.Setenv("HOME", root.ws)
			case "linked ancestor":
				alias := filepath.Join(t.TempDir(), "alias")
				must(t, os.Symlink(root.ws, alias))
				f.ws = filepath.Join(alias, "packages/app")
			case "linked gitdir":
				gitdir := filepath.Join(t.TempDir(), "metadata")
				must(t, os.Rename(filepath.Join(root.ws, ".git"), gitdir))
				must(t, os.Symlink(gitdir, filepath.Join(root.ws, ".git")))
			case "common gitdir":
				must(t, os.WriteFile(filepath.Join(root.ws, ".git/commondir"), []byte(t.TempDir()), 0600))
			case "Git override":
				t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "other"))
			case "shallow":
				must(t, os.WriteFile(filepath.Join(root.ws, ".git/shallow"), []byte("fixture"), 0600))
			case "root parent link":
				dest := t.TempDir()
				must(t, os.Rename(filepath.Join(root.ws, ".claude"), filepath.Join(dest, "old")))
				must(t, os.Symlink(dest, filepath.Join(root.ws, ".claude")))
				want = ErrPath
			case "root tracked removal", "root tracked swap":
				name := leaf
				if kind == "root tracked swap" {
					name = ".claude/.fleet-settings-swap"
				}
				must(t, os.WriteFile(filepath.Join(root.ws, name), []byte("{}"), 0600))
				root.git(t, "add", "-f", name)
				root.git(t, "commit", "-qm", "tracked root entry")
				root.git(t, "rm", "-q", name)
				want = ErrPath
			}
			if reply := f.call(t, Request{}); reply.Problem != want.Error() || reply.Snapshot != nil {
				t.Fatal(reply)
			}
			if _, err := os.Lstat(filepath.Join(root.ws, leaf)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("unexpected root write", err)
			}
		})
	}
}

type ownershipFixture struct {
	fs.FileInfo
	uid uint32
}

func (f ownershipFixture) Sys() any { return &syscall.Stat_t{Uid: f.uid} }

func TestLocationOwnershipAndMounts(t *testing.T) {
	f := makeFixture(t)
	nested := nestedWorkspace(t, f)
	info, err := os.Lstat(f.ws)
	must(t, err)
	if !ownedDir(info) || ownedDir(ownershipFixture{info, uint32(os.Geteuid() + 1)}) {
		t.Fatal("foreign directory ownership accepted")
	}
	ctx := context.Background()
	for _, name := range []string{"packages", "packages/app", ".git", ".git/info/exclude", ".claude", leaf, ".claude/.fleet-settings-swap", "packages/.mcp.json", "packages/app/" + leaf} {
		t.Run(name, func(t *testing.T) {
			mounts := mountPoints{filepath.Join(f.ws, name): true}
			if c, err := openCheckout(ctx, nested.ws, mounts); err != ErrScope {
				if c != nil {
					c.tree.Close()
				}
				t.Fatal("did not hold mounted path", err)
			}
		})
	}
	c, err := openCheckout(ctx, nested.ws, mountPoints{f.ws: true, filepath.Join(f.ws, ".claude/hooks"): true})
	must(t, err)
	c.tree.Close()
}
