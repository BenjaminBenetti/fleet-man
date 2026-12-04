package projectsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	ps "github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
)

func TestBeforeRemovalReportsFailedInspection(t *testing.T) {
	dir := t.TempDir()
	call := func(context.Context, ps.Request) (ps.Reply, error) { return ps.Reply{}, ps.ErrScope }
	err := reconcile(t.Context(), dir, "fixture", true, call)
	if !errors.Is(err, ps.ErrScope) || !strings.Contains(err.Error(), "no recovery copy made") {
		t.Fatalf("unexpected final sync warning: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("failed inspection produced settings state", err)
	}
}

func TestUnsupportedAndDisabledDoNoWork(t *testing.T) {
	for _, typ := range []fleet.BackendType{fleet.BackendDevcontainer, fleet.BackendKubernetes, fleet.BackendCoder, fleet.BackendCodespaces} {
		t.Run(string(typ), func(t *testing.T) {
			b := backendutil.NewForInstance(&fleet.Instance{Backend: typ}, false)
			for _, enabled := range []bool{false, true} {
				f := &fleet.Fleet{Settings: fleet.FleetSettings{ClaudeCodeMount: enabled}}
				if enabled && (typ == fleet.BackendDevcontainer || typ == fleet.BackendKubernetes && b.SupportsSharedMounts()) {
					if !Enabled(f, b) {
						t.Fatal("supported mount was disabled")
					}
					continue
				}
				if err := Sync(context.Background(), f, b, ""); err != nil {
					t.Fatal("ineligible backend entered synchronization", err)
				}
			}
		})
	}
}

// Two checkouts publish changes made on the same revision at once: the
// first is taken, the second merges into it, and nothing is held.
func TestConcurrentPublishesMerge(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	scope := ps.Hash([]byte("fixture scope"))
	base := ps.Common{Scope: scope, Digest: ps.Hash([]byte("{}"))}
	docs := [][]byte{[]byte(`{"enabledMcpjsonServers":["fixture"]}`), []byte(`{"disabledMcpjsonServers":["fixture"]}`)}
	gate := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(len(docs))
	results := make(chan error, len(docs))
	for _, data := range docs {
		go func() {
			call := func(_ context.Context, r ps.Request) (ps.Reply, error) {
				if r.Expect != "" {
					return ps.Reply{}, nil
				}
				ready.Done()
				<-gate
				return ps.Reply{Snapshot: &ps.Snapshot{Scope: scope, Common: base, Kind: "regular", Data: data}}, nil
			}
			results <- reconcile(ctx, dir, "fixture", true, call)
		}()
	}
	ready.Wait()
	close(gate)
	for range docs {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if recoveries, _ := filepath.Glob(filepath.Join(dir, "*.recovery")); len(recoveries) != 0 {
		t.Fatal("a recovery copy for a merge", recoveries)
	}
	head, err := os.ReadFile(filepath.Join(dir, scope+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rev ps.Revision
	if err = json.Unmarshal(head, &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Number != 2 || !bytes.Contains(rev.Data, []byte("enabledMcpjsonServers")) || !bytes.Contains(rev.Data, []byte("disabledMcpjsonServers")) {
		t.Fatal(rev.Number, string(rev.Data))
	}
	// Both revisions are kept as bases for later merges.
	for _, data := range [][]byte{rev.Data} {
		if got := readBase(dir, scope, ps.Hash(data)); !bytes.Equal(got, data) {
			t.Fatal("base not kept", string(got))
		}
	}
}

func TestBasesArePruned(t *testing.T) {
	dir := t.TempDir()
	scope := ps.Hash([]byte("s"))
	for n := range keptBases + 5 {
		if err := writeBase(dir, scope, ps.Revision{Number: uint64(n + 1), Data: []byte(fmt.Sprintf(`{"n":%d}`, n))}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(baseDir(dir, scope))
	if err != nil || len(entries) != keptBases {
		t.Fatal(len(entries), err)
	}
	if readBase(dir, scope, ps.Hash([]byte(`{"n":0}`))) != nil || readBase(dir, scope, ps.Hash([]byte(fmt.Sprintf(`{"n":%d}`, keptBases+4)))) == nil {
		t.Fatal("pruned the wrong bases")
	}
	if string(readBase(dir, scope, ps.Hash([]byte("{}")))) != "{}" {
		t.Fatal("the seed is always a base")
	}
}

// stagingBackend stages Fleet its own way (fleetlaunch.Stager) and runs a
// helper whose reply is reply, or that fails when reply is empty.
type stagingBackend struct {
	backend.Backend
	stages int
	reply  string
}

func (b *stagingBackend) SupportsSharedMounts() bool { return true }
func (b *stagingBackend) StageFleet(string, func() error) (bool, error) {
	b.stages++
	return true, nil
}
func (b *stagingBackend) ExecCommandQuiet(string, []string) *backend.Cmd {
	if b.reply == "" {
		return backend.NewCmd(exec.Command("false"), nil)
	}
	return backend.NewCmd(exec.Command("echo", b.reply), nil)
}

// An instance from an older Fleet has a staged binary without the helper:
// sync stages this daemon's binary first, once per workspace, and again
// after the helper could not be reached.
func TestSyncStagesTheHelper(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fleet.Fleet{Name: "alpha", Remote: "git@example.com:a/b.git", Settings: fleet.FleetSettings{ClaudeCodeMount: true}}
	b := &stagingBackend{}
	ws := filepath.Join(t.TempDir(), "w")
	if err := Sync(context.Background(), f, b, ws); !errors.Is(err, errTransport) || b.stages != 1 {
		t.Fatalf("%v, staged %d times", err, b.stages)
	}
	b.reply = `{"Problem":"` + ps.ErrPath.Error() + `"}`
	if err := Sync(context.Background(), f, b, ws); !errors.Is(err, ps.ErrPath) || b.stages != 2 {
		t.Fatalf("after a failure: %v, staged %d times", err, b.stages)
	}
	if err := Sync(context.Background(), f, b, ws); !errors.Is(err, ps.ErrPath) || b.stages != 2 {
		t.Fatalf("a reachable helper was staged again: %v, %d", err, b.stages)
	}
}
