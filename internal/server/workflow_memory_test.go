package server

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

const memoryWorkflowYAML = `
name: pipe
entry_stage: build
memory_limit_gb: 1
stages:
  build:
    agent: worker
    inputs: {event: run.trigger_payload}
`

// memorySetup saves fleet alpha with the pipe workflow, limited to limitGB,
// and the given instances, and starts a service whose hub runs.
func memorySetup(t *testing.T, limitGB float64, instances ...*fleet.Instance) (*service, fleet.Workflow) {
	t.Helper()
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := fleet.ParseWorkflow([]byte(memoryWorkflowYAML))
	if err != nil {
		t.Fatal(err)
	}
	w.MemoryLimitGB = limitGB
	if err := w.Validate([]fleet.Agent{sharedWorker}); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Remote: "git@x:a.git", Settings: fleet.FleetSettings{Agents: []fleet.Agent{sharedWorker}, Workflows: []fleet.Workflow{w}}, Instances: instances}}}); err != nil {
		t.Fatal(err)
	}
	svc := newService()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.hub.run(ctx)
	return svc, w
}

func memoryRun(w fleet.Workflow, id string, started time.Time) *workflowRun {
	r := &workflowRun{ID: id, Fleet: "alpha", Workflow: w.Name, Status: "running", Started: started, Round: 1, Payload: json.RawMessage(`{}`), Definition: w, Agents: map[string]fleet.Agent{"worker": sharedWorker}, Current: map[string]int{}, Returns: map[string]int32{}, SharedInstance: true}
	r.ready("", nil)
	return r
}

// busyRun is a run whose first stage is in progress.
func busyRun(w fleet.Workflow, id string, started time.Time) *workflowRun {
	r := memoryRun(w, id, started)
	r.Visits[0].Status = "running"
	return r
}

// measure sets what the stats poller measured, and when its pass started.
func measure(svc *service, passed time.Time, mb map[string]float64) {
	done := make(chan struct{})
	svc.hub.post(func(h *hub) {
		h.runtime = map[string]*fleetgrpc.InstanceRuntime{}
		for name, m := range mb {
			h.runtime["alpha/"+name] = &fleetgrpc.InstanceRuntime{Fleet: "alpha", Instance: name, Stats: &fleetgrpc.ContainerStats{MemoryMb: m}}
		}
		h.activityPassAt = passed
		close(done)
	})
	<-done
}

func gate(svc *service, r *workflowRun, now time.Time) string {
	st, err := state.Load()
	if err != nil {
		return err.Error()
	}
	svc.workflowMemory.mu.Lock()
	defer svc.workflowMemory.mu.Unlock()
	return svc.memoryGateLocked(st, r, r.Visits[0], memoryLimit(st, r), now)
}

func setInstanceStatus(t *testing.T, name string, status fleet.InstanceStatus) {
	t.Helper()
	if err := state.Update(func(st *state.State) error {
		for _, inst := range st.Fleets["alpha"].Instances {
			if inst.Name == name {
				inst.Status = status
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A stage that needs a new instance waits while the instances of its
// workflow's own runs use more than its limit, or are not measured yet.
func TestWorkflowMemoryGate(t *testing.T) {
	now := time.Now()
	running := &fleet.Instance{Name: "wf-aaaaaaaaaaaaaaaaaaaaaaaa", WorkflowRun: "aaaaaaaaaaaaaaaaaaaaaaaa", Status: fleet.StatusRunning}
	other := &fleet.Instance{Name: "wf-cccccccccccccccccccccccc", WorkflowRun: "cccccccccccccccccccccccc", Status: fleet.StatusRunning}
	svc, w := memorySetup(t, 1, running, other)
	svc.noteWorkflowRun(busyRun(w, "aaaaaaaaaaaaaaaaaaaaaaaa", now.Add(-time.Hour)))
	// Another workflow's run uses plenty: it does not count.
	svc.noteWorkflowRun(&workflowRun{ID: "cccccccccccccccccccccccc", Fleet: "alpha", Workflow: "other", Status: "running"})
	r := memoryRun(w, "bbbbbbbbbbbbbbbbbbbbbbbb", now.Add(-time.Minute))

	for _, tc := range []struct {
		name   string
		passed time.Time
		mb     map[string]float64
		want   string
	}{
		{"over the limit", now, map[string]float64{running.Name: 1536, other.Name: 1 << 20}, "waiting for memory: this workflow's runs use 1.5 GB of its 1 GB limit"},
		{"under it", now, map[string]float64{running.Name: 600, other.Name: 1 << 20}, ""},
		{"not measured", now, map[string]float64{other.Name: 1}, "waiting for memory: measuring the memory of " + running.Name},
		{"measured too long ago", now.Add(-time.Minute), map[string]float64{running.Name: 1}, "waiting for memory: measuring the memory of " + running.Name},
	} {
		measure(svc, tc.passed, tc.mb)
		if got := gate(svc, r, now); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if svc.hub.statsWantedUntil.Load() <= now.UnixNano() {
		t.Fatal("the stats poller was not asked to keep measuring")
	}

	// One that is still starting counts as no room.
	setInstanceStatus(t, running.Name, fleet.StatusCreating)
	measure(svc, now, map[string]float64{})
	if got := gate(svc, r, now); got != "waiting for memory: "+running.Name+" is still starting" {
		t.Fatalf("starting: %q", got)
	}
	// Gone, or going, it counts for nothing.
	setInstanceStatus(t, running.Name, fleet.StatusDeleting)
	if got := gate(svc, r, now); got != "" {
		t.Fatalf("deleting: %q", got)
	}
	// The limit as it is saved now applies, not the one the run froze.
	if err := state.Update(func(st *state.State) error {
		st.Fleets["alpha"].Settings.Workflows[0].MemoryLimitGB = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if st, _ := state.Load(); memoryLimit(st, r) != 0 || r.Definition.MemoryLimitGB != 1 {
		t.Fatal("the saved limit was not used")
	}
}

// Waiting stages go in the order their runs started; one whose run stopped
// asking is forgotten.
func TestWorkflowMemoryGateOrder(t *testing.T) {
	now := time.Now()
	held := &fleet.Instance{Name: "wf-aaaaaaaaaaaaaaaaaaaaaaaa", WorkflowRun: "aaaaaaaaaaaaaaaaaaaaaaaa", Status: fleet.StatusRunning}
	svc, w := memorySetup(t, 1, held)
	svc.noteWorkflowRun(busyRun(w, "aaaaaaaaaaaaaaaaaaaaaaaa", now.Add(-time.Hour)))
	early := memoryRun(w, "bbbbbbbbbbbbbbbbbbbbbbbb", now.Add(-2*time.Minute))
	late := memoryRun(w, "cccccccccccccccccccccccc", now.Add(-time.Minute))
	measure(svc, now, map[string]float64{held.Name: 2048})
	for _, r := range []*workflowRun{late, early} {
		if got := gate(svc, r, now); !strings.HasPrefix(got, "waiting for memory: this workflow's runs use 2 GB") {
			t.Fatalf("over the limit: %q", got)
		}
	}
	measure(svc, now, map[string]float64{held.Name: 100})
	if got := gate(svc, late, now); got != "waiting for memory: an earlier run of this workflow goes first" {
		t.Fatalf("the later run: %q", got)
	}
	if got := gate(svc, early, now); got != "" {
		t.Fatalf("the earlier run: %q", got)
	}
	if got := gate(svc, late, now); got != "" {
		t.Fatalf("the later run, once the earlier one went: %q", got)
	}
	// An earlier run that stopped asking holds nothing back.
	measure(svc, now, map[string]float64{held.Name: 2048})
	gate(svc, early, now)
	later := now.Add(memoryWaiterTTL + time.Second)
	measure(svc, later, map[string]float64{held.Name: 100})
	if got := gate(svc, late, later); got != "" {
		t.Fatalf("after the earlier run stopped asking: %q", got)
	}
	if got := formatMB(512); got != "512 MB" {
		t.Fatalf("formatMB(512) = %q", got)
	}
}

// A run whose workflow is over its limit waits without creating anything,
// and its stage's deadline does not run; once there is room it creates its
// instance and starts its clock then.
func TestWorkflowMemoryLimitHoldsARun(t *testing.T) {
	now := time.Now()
	busy := &fleet.Instance{Name: "wf-aaaaaaaaaaaaaaaaaaaaaaaa", WorkflowRun: "aaaaaaaaaaaaaaaaaaaaaaaa", Status: fleet.StatusRunning}
	svc, w := memorySetup(t, 1, busy)
	svc.noteWorkflowRun(busyRun(w, "aaaaaaaaaaaaaaaaaaaaaaaa", now.Add(-time.Hour)))
	r := memoryRun(w, "bbbbbbbbbbbbbbbbbbbbbbbb", now.Add(-2*time.Hour))
	measure(svc, now, map[string]float64{busy.Name: 3000})

	orig, origTimeout := jobRunCreate, workflowStageTimeout
	workflowStageTimeout = time.Hour
	done := make(chan struct{})
	var mu sync.Mutex
	var creates []string
	jobRunCreate = func(_ context.Context, _, instance, _, _ string, _ bool, _ fleet.BackendType) error {
		mu.Lock()
		creates = append(creates, instance)
		mu.Unlock()
		<-done
		return nil
	}
	defer func() {
		close(done)
		for _, s := range svc.jobs.summaries() {
			<-svc.jobs.get(s.JobId).exited
		}
		jobRunCreate, workflowStageTimeout = orig, origTimeout
	}()

	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	// Held for longer than its stage may take: it still waits.
	r.Visits[0].Started = now.Add(-2 * time.Hour)
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	v := r.Visits[0]
	if r.Status != "running" || v.Status != "pending" || v.Created != nil || !heldForMemory(v) {
		t.Fatalf("held: run %s %s; visit %+v", r.Status, r.Failure, v)
	}
	if got := r.summary().GetWaiting(); got != "waiting for memory: this workflow's runs use 2.93 GB of its 1 GB limit" {
		t.Fatalf("summary waiting %q", got)
	}
	if st, _ := state.Load(); len(st.Fleets["alpha"].Instances) != 1 {
		t.Fatalf("instances %+v", st.Fleets["alpha"].Instances)
	}

	measure(svc, time.Now(), map[string]float64{busy.Name: 200})
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	if v.Status != "creating" || v.Waiting != "" || v.Created == nil || time.Since(v.Started) > time.Minute || r.summary().GetWaiting() != "" {
		t.Fatalf("let through: %+v", v)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(creates) != 1 || creates[0] != "wf-"+r.ID {
		t.Fatalf("creates %v", creates)
	}
}

// Waiting only helps while a run holding the memory has a stage in progress.
// When none does, the earliest waiting run goes anyway, and counts as in
// progress at once, so the next one waits for its instance.
func TestWorkflowMemoryGateNeverWaitsOnNothing(t *testing.T) {
	now := time.Now()
	own := &fleet.Instance{Name: "wf-aaaaaaaaaaaaaaaaaaaaaaaa", WorkflowRun: "aaaaaaaaaaaaaaaaaaaaaaaa", Status: fleet.StatusRunning}
	svc, w := memorySetup(t, 1, own)
	// A single instance run whose stage on a second deploy target waits on the
	// run's own first instance: nothing of it is in progress.
	stuck := memoryRun(w, "aaaaaaaaaaaaaaaaaaaaaaaa", now.Add(-time.Hour))
	stuck.Visits[0].Instance = "wf-aaaaaaaaaaaaaaaaaaaaaaaa-t2"
	svc.noteWorkflowRun(stuck)
	later := memoryRun(w, "bbbbbbbbbbbbbbbbbbbbbbbb", now.Add(-time.Minute))
	measure(svc, now, map[string]float64{own.Name: 4096})

	if got := gate(svc, stuck, now); got != "" {
		t.Fatalf("the stuck run waits on itself: %q", got)
	}
	if got := gate(svc, later, now); got != "waiting for memory: this workflow's runs use 4 GB of its 1 GB limit" {
		t.Fatalf("the next run, while the stuck one creates its instance: %q", got)
	}
	// Its next pass finds nothing in progress, its create failed say: measuring,
	// too, waits only on a run in progress.
	svc.noteWorkflowRun(stuck)
	measure(svc, now.Add(-time.Minute), nil)
	if got := gate(svc, later, now); got != "" {
		t.Fatalf("measuring an instance nothing runs in: %q", got)
	}
}
