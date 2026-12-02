package projectsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	ps "github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
)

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

func TestConcurrentPublishAndCheckpoint(t *testing.T) {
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
	var held, accepted int
	for range docs {
		switch err := <-results; {
		case err == nil:
			accepted++
		case errors.Is(err, ps.ErrConflict):
			held++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || held != 1 {
		t.Fatalf("accepted %d, held %d", accepted, held)
	}
	recoveries, err := filepath.Glob(filepath.Join(dir, "*.recovery"))
	if err != nil || len(recoveries) != 1 {
		t.Fatal(recoveries, err)
	}
	backup, err := os.ReadFile(recoveries[0])
	if err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(filepath.Join(dir, scope+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rev ps.Revision
	if err = json.Unmarshal(head, &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Number != 1 || bytes.Equal(backup, rev.Data) {
		t.Fatal("concurrent documents not preserved independently")
	}
}
