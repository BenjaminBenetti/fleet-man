//go:build linux

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/mounts/projectsync"
	ps "github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
	"github.com/BenjaminBenetti/fleet-man/internal/svcruntime/svcruntimetest"
)

// The devcontainer transport runs a fresh checkout helper for every daemon
// request. Restrict the substitute to the argv and stdin path used in production.
func TestDestroySettingsPeer(t *testing.T) {
	backing := os.Getenv("FLEET_TEST_DESTROY_BACKING")
	if backing == "" {
		return
	}
	wd, err := os.Getwd()
	if err != nil || ps.ServeCheckout(context.Background(), os.Stdin, os.Stdout, wd, backing) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestDestroyImmediatelyAfterProjectSettingsSave(t *testing.T) {
	const leaf = ".claude/settings.local.json"
	const legacy = `{"disabledMcpjsonServers":["historical"]}`
	const edit = `{"disabledMcpjsonServers":["new-denial"],"opaque":9007199254740993}`
	for _, tc := range []struct {
		name    string
		backing string
		rename  bool
	}{
		{"empty-direct", "{}", false}, {"empty-rename", "{}", true},
		{"populated-direct", legacy, false}, {"populated-rename", legacy, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateFleetDir(t)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("FLEET_SSH_AGENT_SOCK", "off")
			stubHostServices(t, svcruntimetest.New("docker"))
			oldDown := jobDownInstance
			jobDownInstance = func(*fleet.Instance) error { return nil }
			t.Cleanup(func() { jobDownInstance = oldDown })

			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			tmp := t.TempDir()
			backing := filepath.Join(tmp, "claude-settings.local.json")
			write(backing, tc.backing)
			shim := filepath.Join(tmp, "devcontainer")
			write(shim, `#!/bin/sh
set -eu
[ "$#" = 5 ] && [ "$1" = exec ] && [ "$2" = --workspace-folder ] && [ "$4" = /usr/bin/fleet ] && [ "$5" = project-settings ] || exit 1
cd "$3"
exec "$FLEET_TEST_DESTROY_PEER" -test.run='^TestDestroySettingsPeer$'
`)
			if err := os.Chmod(shim, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FLEET_TEST_DESTROY_PEER", os.Args[0])
			t.Setenv("FLEET_TEST_DESTROY_BACKING", backing)
			t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
			t.Setenv("PATH", tmp+string(os.PathListSeparator)+os.Getenv("PATH"))
			repo := t.TempDir()
			gitInitOnBranch(t, repo, "main")
			f := &fleet.Fleet{Name: "alpha", Remote: repo, Settings: fleet.FleetSettings{ClaudeCodeMount: true}}
			clone := func(name string) *fleet.Instance {
				t.Helper()
				ws := filepath.Join(tmp, name)
				gitIn(t, tmp, "clone", "-q", "--no-local", "--", repo, ws)
				return &fleet.Instance{Name: name, WorkspaceDir: ws, ContainerID: "fixture-" + name, Status: fleet.StatusRunning, Backend: fleet.BackendDevcontainer}
			}
			syncOne := func(i *fleet.Instance) {
				t.Helper()
				if err := projectsync.Sync(t.Context(), f, backendutil.NewForInstance(i, false), i.WorkspaceDir); err != nil {
					t.Fatalf("%s sync: %v", i.Name, err)
				}
			}
			writer, sibling := clone("writer"), clone("sibling")
			f.Instances = []*fleet.Instance{writer, sibling}
			seedFleets(t, map[string]*fleet.Fleet{f.Name: f})
			// The old shared file seeds the project.
			for _, i := range f.Instances {
				syncOne(i)
				requireSameFile(t, filepath.Join(i.WorkspaceDir, leaf), []byte(tc.backing))
			}
			path := filepath.Join(writer.WorkspaceDir, leaf)
			if tc.rename {
				write(path+".tmp", edit)
				if err := os.Rename(path+".tmp", path); err != nil {
					t.Fatal(err)
				}
			} else {
				write(path, edit)
			}
			// No poll or explicit writer sync between the save and DestroyInstance.
			done := awaitDone(t, destroyOne(t, newService(), writer.Name))
			if !done.GetSuccess() || len(done.GetWarnings()) != 0 {
				t.Fatalf("destroy failed or reported a warning: %v, %v", done.GetError(), done.GetWarnings())
			}
			if _, err := os.Stat(writer.WorkspaceDir); !os.IsNotExist(err) || loadInstanceSnapshot(f.Name, writer.Name) != nil {
				t.Fatal("destroy left the writer workspace or record")
			}
			for _, i := range []*fleet.Instance{sibling, clone("recreated")} {
				syncOne(i)
				requireSameFile(t, filepath.Join(i.WorkspaceDir, leaf), []byte(edit))
			}
			requireSameFile(t, backing, []byte(tc.backing))
		})
	}
}
