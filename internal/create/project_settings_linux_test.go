//go:build linux

package create

import (
	"context"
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
	cmd.Dir = ws
	cmd.Env = append(os.Environ(), "FLEET_TEST_PROJECT_BACKING="+b.backings[ws])
	return backend.NewCmd(cmd, nil)
}
func (b *settingsBackend) ExecCommand(string, []string) *backend.Cmd {
	// Nothing from the login, hook or application installer runs on the host.
	return backend.NewCmd(exec.Command("false"), nil)
}

func TestProjectSettingsTwoCheckoutsAndRebuild(t *testing.T) {
	for _, tier := range []string{"shared", "copy"} {
		t.Run(tier, func(t *testing.T) { exerciseCheckouts(t, tier) })
	}
}

func exerciseCheckouts(t *testing.T, tier string) {
	t.Setenv("HOME", t.TempDir())
	repo := gitFixtureRepo(t)
	ctx := context.Background()
	settings := fleet.FleetSettings{ClaudeCodeMount: true}
	f := &fleet.Fleet{Name: "alpha", Remote: repo, Settings: settings}
	backendFixture := &settingsBackend{backings: map[string]string{}}
	shared := filepath.Join(t.TempDir(), "claude-settings.local.json")
	syncOne := func(ws string) {
		t.Helper()
		if err := projectsync.Sync(ctx, f, backendFixture, ws); err != nil {
			t.Fatal(err)
		}
	}
	const leaf = ".claude/settings.local.json"
	for _, name := range []string{"first", "second"} {
		ws := filepath.Join(t.TempDir(), "custom-workspace")
		if out, err := exec.Command("git", "clone", "-q", "--", repo, ws).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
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
		cmd := exec.Command("sh", "-ec", `test -f "$1" && test ! -L "$1" && git check-ignore -q -- "$1" && cat "$1"`, "reader", leaf)
		cmd.Dir = ws
		if out, err := cmd.Output(); err != nil || string(out) != data {
			t.Fatalf("fresh reader got %q: %v", out, err)
		}
	}
	save(first, choices)
	syncOne(first)
	syncOne(second)
	for range 2 {
		launch(first, choices)
		launch(second, choices)
	}
	t.Log("same-directory rename propagated approval, rejection and unknown numeric value; two independent readers per checkout")
	// Leave the second checkout one revision behind. Only the actual
	// rebuild provisioning hook can bring that revision in.
	choices = choices[:len(choices)-1] + `,"beforeRebuild":true}`
	save(first, choices)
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
	}
	t.Log("RunRebuild completed; both checkouts still have regular, ignored files with both decisions")
	// Both edit from the same base. A rejection stays in the losing checkout
	// and is never replaced with the winner's approval.
	save(first, `{"enabledMcpjsonServers":["fixture-new"]}`)
	save(second, `{"disabledMcpjsonServers":["fixture-new"]}`)
	syncOne(first)
	if err := projectsync.Sync(ctx, f, backendFixture, second); err != projectsettings.ErrConflict {
		t.Fatalf("concurrent edit = %v", err)
	}
	launch(second, `{"disabledMcpjsonServers":["fixture-new"]}`)
	if err := os.Remove(filepath.Join(first, leaf)); err != nil {
		t.Fatal(err)
	}
	syncOne(first)
	launch(first, "{}")
	if err := projectsync.Sync(ctx, f, backendFixture, second); err != projectsettings.ErrConflict {
		t.Fatalf("stale editor after reset: %v", err)
	}
}
