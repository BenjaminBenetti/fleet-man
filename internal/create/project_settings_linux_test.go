//go:build linux

package create

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/mounts/projectsync"
	"github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"github.com/BenjaminBenetti/fleet-man/internal/svcruntime"
)

// Only the transport and unrelated container setup are fake. Every settings
// exec launches a fresh process running the same request handler as Fleet.
func TestProjectSettingsPeer(t *testing.T) {
	backing := os.Getenv("FLEET_TEST_PROJECT_BACKING")
	if backing == "" {
		return
	}
	dir, err := os.Getwd()
	if err != nil || projectsettings.ServeCheckout(context.Background(), os.Stdin, os.Stdout, dir, backing) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

type settingsBackend struct {
	backend.Backend
	backings map[string]string
	workdirs map[string]string
	rebuilds int
}

func (b *settingsBackend) SupportsSharedMounts() bool                    { return true }
func (b *settingsBackend) SupportsRebuild() bool                         { return true }
func (b *settingsBackend) StageFleet(string, func() error) (bool, error) { return false, nil }
func (b *settingsBackend) Rebuild(string, string, []backend.Mount) (*backend.UpResult, error) {
	b.rebuilds++
	return &backend.UpResult{ContainerID: "rebuilt-fixture"}, nil
}
func (b *settingsBackend) ExecCommandQuiet(ws string, args []string) *backend.Cmd {
	if !slices.Equal(args, []string{"/usr/bin/fleet", "project-settings"}) {
		panic(fmt.Sprintf("unexpected exec %q", args))
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestProjectSettingsPeer$")
	cmd.Dir = b.workdirs[ws]
	cmd.Env = append(os.Environ(), "FLEET_TEST_PROJECT_BACKING="+b.backings[ws])
	return backend.NewCmd(cmd, nil)
}
func (b *settingsBackend) ExecCommand(string, []string) *backend.Cmd {
	// Nothing from the login, hook or application installer runs on the host.
	return backend.NewCmd(exec.Command("false"), nil)
}

func TestProjectSettingsTwoCheckoutsAndRebuild(t *testing.T) {
	for _, tier := range []string{"shared", "copy"} {
		t.Run(tier, func(t *testing.T) { exerciseCheckouts(t, tier, ".") })
	}
}

func TestProjectSettingsNestedWorkspaceAndRebuild(t *testing.T) {
	exerciseCheckouts(t, "shared", "packages/app")
}

func exerciseCheckouts(t *testing.T, tier, workspace string) {
	t.Setenv("HOME", t.TempDir())
	repo := gitFixtureRepo(t)
	ctx := context.Background()
	settings := fleet.FleetSettings{ClaudeCodeMount: true}
	f := &fleet.Fleet{Name: "alpha", Remote: repo, Settings: settings}
	backendFixture := &settingsBackend{backings: map[string]string{}, workdirs: map[string]string{}}
	shared := filepath.Join(t.TempDir(), "claude-settings.local.json")
	syncOne := func(ws string) {
		t.Helper()
		if err := projectsync.Sync(ctx, f, backendFixture, ws); err != nil {
			t.Fatal(err)
		}
	}
	const leaf = ".claude/settings.local.json"
	const mount = "/workspaces/custom-workspace"
	if workspace != "." {
		if err := os.MkdirAll(filepath.Join(repo, workspace), 0700); err != nil {
			t.Fatal(err)
		}
		for name, contents := range map[string]string{
			".devcontainer/devcontainer.json":     `{"workspaceFolder":"/workspaces/custom-workspace/packages/app"}`,
			filepath.Join(workspace, ".mcp.json"): `{"mcpServers":{"fixture-yes":{},"fixture-no":{}}}`,
		} {
			if err := os.WriteFile(filepath.Join(repo, name), []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "nested workspace"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatal(string(out), err)
			}
		}
	}
	for _, name := range []string{"first", "second"} {
		ws := filepath.Join(t.TempDir(), "custom-workspace")
		if out, err := exec.Command("git", "clone", "-q", "--", repo, ws).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
		cfg := struct{ WorkspaceFolder string }{mount}
		config, err := os.ReadFile(filepath.Join(ws, ".devcontainer/devcontainer.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(config, &cfg); err != nil {
			t.Fatal(err)
		}
		cwd, err := filepath.Rel(mount, cfg.WorkspaceFolder)
		if err != nil || cwd != workspace {
			t.Fatalf("unexpected configured workspace %q", cfg.WorkspaceFolder)
		}
		backendFixture.workdirs[ws] = filepath.Join(ws, cwd)
		if err := os.MkdirAll(filepath.Join(ws, ".claude"), 0700); err != nil {
			t.Fatal(err)
		}
		backing := shared
		if tier == "copy" {
			backing = filepath.Join(t.TempDir(), "claude-settings.local.json")
		}
		if err := os.WriteFile(backing, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		backendFixture.backings[ws] = backing
		f.Instances = append(f.Instances, &fleet.Instance{Name: name, WorkspaceDir: ws, ContainerID: "fixture-" + name, Status: fleet.StatusRunning})
		syncOne(ws)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}); err != nil {
		t.Fatal(err)
	}
	first, second := f.Instances[0].WorkspaceDir, f.Instances[1].WorkspaceDir
	choices := `{"enabledMcpjsonServers":["fixture-yes"],"disabledMcpjsonServers":["fixture-no"],"unrecognized":{"exact":9007199254740993}}`
	save := func(ws, data string) {
		t.Helper()
		path := filepath.Join(ws, leaf)
		if err := os.WriteFile(path+".new", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	launch := func(ws, data string) {
		t.Helper()
		cmd := exec.Command("sh", "-ec", `cd "$(git rev-parse --show-toplevel)" && test -f "$1" && test ! -L "$1" && git check-ignore -q -- "$1" && cat "$1"`, "reader", leaf)
		cmd.Dir = backendFixture.workdirs[ws]
		if out, err := cmd.Output(); err != nil || string(out) != data {
			t.Fatalf("fresh Git-root reader in %s (workspace %s) got %q: %v", ws, workspace, out, err)
		}
	}
	save(first, choices)
	syncOne(first)
	syncOne(second)
	if _, err := os.Lstat(filepath.Join(second, leaf)); err != nil {
		nested, nestedErr := os.ReadFile(filepath.Join(backendFixture.workdirs[second], leaf))
		t.Fatalf("after root atomic save and both syncs, sibling root leaf: %v; launch-directory leaf = %q (%v)", err, nested, nestedErr)
	}
	for range 2 {
		launch(first, choices)
		launch(second, choices)
	}
	t.Log("same-directory rename propagated approval, rejection and unknown numeric value; two independent readers per checkout")
	// Leave the second checkout one revision behind. Only the actual
	// rebuild provisioning hook can bring that revision in.
	choices = choices[:len(choices)-1] + `,"beforeRebuild":true}`
	if err := os.WriteFile(filepath.Join(first, leaf), []byte(choices), 0600); err != nil {
		t.Fatal(err)
	}
	syncOne(first)
	stubInstanceBackend(t, backendFixture)
	previous := sharedServicesFor
	sharedServicesFor = func(*fleet.Instance) svcruntime.Runtime { return nil }
	t.Cleanup(func() { sharedServicesFor = previous })
	if err := RunRebuild(ctx, f.Name, "second", false); err != nil {
		t.Fatal(err)
	}
	if backendFixture.rebuilds != 1 || loadInstance(t, "second").ContainerID != "rebuilt-fixture" {
		t.Fatal("rebuild did not complete")
	}
	for _, ws := range []string{first, second} {
		launch(ws, choices)
		if workspace != "." {
			if _, err := os.Lstat(filepath.Join(backendFixture.workdirs[ws], leaf)); !os.IsNotExist(err) {
				t.Fatalf("unexpected launch-local entry in %s: %v", workspace, err)
			}
		}
	}
	t.Log("in-place save followed by RunRebuild completed; both checkouts still have regular, ignored files with both decisions")
	// Both edit from the same base: the edits merge, and both checkouts get
	// the merged settings.
	save(first, `{"enabledMcpjsonServers":["fixture-new"]}`)
	save(second, `{"disabledMcpjsonServers":["fixture-new"]}`)
	syncOne(first)
	syncOne(second)
	syncOne(first)
	merged, err := os.ReadFile(filepath.Join(first, leaf))
	if err != nil {
		t.Fatal(err)
	}
	if string(merged) != `{"enabledMcpjsonServers":["fixture-new"],"disabledMcpjsonServers":["fixture-new"]}` {
		t.Fatalf("merged %s", merged)
	}
	launch(second, string(merged))
	// Removing the file resets the settings everywhere.
	if err := os.Remove(filepath.Join(first, leaf)); err != nil {
		t.Fatal(err)
	}
	syncOne(first)
	syncOne(second)
	launch(first, "{}")
	launch(second, "{}")
}

// A fleet upgraded with instances of both kinds: an old one still links to
// the fleet's shared file, which has content, and new ones have none. The
// first new checkout seeds the project from that file, the old one joins as
// a regular file once its helper is current, and from then on an edit in any
// of them reaches the others.
func TestProjectSettingsMixedFleet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := gitFixtureRepo(t)
	ctx := context.Background()
	f := &fleet.Fleet{Name: "alpha", Remote: repo, Settings: fleet.FleetSettings{ClaudeCodeMount: true}}
	b := &settingsBackend{backings: map[string]string{}, workdirs: map[string]string{}}
	shared := filepath.Join(t.TempDir(), "claude-settings.local.json")
	old := `{"permissions":{"allow":["Bash(ls)"]}}`
	if err := os.WriteFile(shared, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	const leaf = ".claude/settings.local.json"
	checkouts := map[string]string{}
	for _, name := range []string{"old", "new1", "new2"} {
		ws := filepath.Join(t.TempDir(), "w")
		if out, err := exec.Command("git", "clone", "-q", "--", repo, ws).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
		if err := os.MkdirAll(filepath.Join(ws, ".claude"), 0700); err != nil {
			t.Fatal(err)
		}
		if name == "old" {
			if err := os.Symlink(shared, filepath.Join(ws, leaf)); err != nil {
				t.Fatal(err)
			}
		}
		b.workdirs[ws], b.backings[ws] = ws, shared
		checkouts[name] = ws
	}
	// One pass publishes an edit; the next brings it to the checkouts that
	// synced before it.
	pass := func() {
		t.Helper()
		for range 2 {
			for _, name := range []string{"new1", "new2", "old"} {
				if err := projectsync.Sync(ctx, f, b, checkouts[name]); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
	}
	expect := func(want string) {
		t.Helper()
		for name, ws := range checkouts {
			info, err := os.Lstat(filepath.Join(ws, leaf))
			got, readErr := os.ReadFile(filepath.Join(ws, leaf))
			if err != nil || readErr != nil || !info.Mode().IsRegular() || string(got) != want {
				t.Fatalf("%s has %q (%v %v)", name, got, err, readErr)
			}
		}
	}
	pass()
	expect(old)
	edit := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkouts[name], leaf), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("new1", `{"permissions":{"allow":["Bash(ls)","Bash(make)"]}}`)
	pass()
	expect(`{"permissions":{"allow":["Bash(ls)","Bash(make)"]}}`)
	edit("old", `{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)"]}}`)
	pass()
	expect(`{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)"]}}`)
	// Two at once merge.
	edit("new1", `{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)","Bash(a)"]}}`)
	edit("new2", `{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)","Bash(b)"]}}`)
	pass()
	expect(`{"permissions":{"allow":["Bash(ls)","Bash(make)","Bash(go test)","Bash(a)","Bash(b)"]}}`)
	// The old shared file stays as it was, for older Fleet binaries.
	if got, err := os.ReadFile(shared); err != nil || string(got) != old {
		t.Fatalf("shared file %q, %v", got, err)
	}
}
