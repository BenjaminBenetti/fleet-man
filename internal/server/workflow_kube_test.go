//go:build !nok8s

package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

func workflowKubeFixture(t *testing.T, limits *fleetgrpc.KubeCluster) (*service, *workflowRun) {
	t.Helper()
	fixture := newKubeFixture(t)
	stubDaemonIdentity(t)
	limits.Context = "minikube"
	id := fixture.add(limits).GetCluster().GetId()
	a := fleet.Agent{Name: "reviewer", Backend: fleet.BackendKubernetes, KubeCluster: id, Command: "python3 review.py"}
	s := &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Remote: "git@x:a.git", Settings: fleet.FleetSettings{Agents: []fleet.Agent{a}}}}}
	if err := state.Save(s); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "0123456789abcdef01234567", Fleet: "alpha", Workflow: "Review", Trigger: "pr", Status: "running", Agents: map[string]fleet.Agent{a.Name: a}, Visits: []*workflowVisit{{Agent: a.Name, Stage: "review", Status: "pending", Instance: "wf-0123456789abcdef01234567-1", Started: time.Now().UTC()}}}
	if err := os.MkdirAll(workflowDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	return fixture.svc, r
}

func TestWorkflowSharesClusterAgentSlotsWithTriggers(t *testing.T) {
	one := int32(1)
	svc, r := workflowKubeFixture(t, &fleetgrpc.KubeCluster{AutomationFireInterval: "0s", AutomationMaxPerAgent: &one})
	orig := jobRunCreate
	done := make(chan struct{})
	jobRunCreate = func(ctx context.Context, _, _, _, _ string, _ bool, bt fleet.BackendType) error { <-done; return nil }
	defer func() {
		close(done)
		for _, s := range svc.jobs.summaries() {
			<-svc.jobs.get(s.JobId).exited
		}
		jobRunCreate = orig
	}()
	var wg sync.WaitGroup
	why := make([]string, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := *r.Visits[0]
			v.Instance = fmt.Sprintf("wf-stage-%d", i)
			why[i], errs[i] = svc.createWorkflowInstance(r, &v)
		}()
	}
	wg.Wait()
	started, queued := 0, 0
	for i := range why {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if why[i] == "" {
			started++
		} else if strings.Contains(why[i], "automation_max_per_agent") {
			queued++
		} else {
			t.Fatal(why[i])
		}
	}
	if started != 1 || queued != 1 {
		t.Fatalf("started=%d queued=%d", started, queued)
	}
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	inst := st.Fleets["alpha"].Instances
	if len(inst) != 1 || inst[0].WorkflowRun != r.ID || inst[0].KubeKey == "" {
		t.Fatalf("instances=%+v", inst)
	}
	// A legacy trigger competes for the exact slot taken by the workflow.
	p := svc.limiter().plan(svc.runChecks(), loadScheduleState, []firingItem{{fleet: "alpha", trigger: fleet.Trigger{Name: "legacy", AgentNames: []string{"reviewer"}}}}, time.Now())[0]
	if len(p.queued) != 1 || len(p.start) != 0 {
		t.Fatalf("legacy firing bypassed workflow reservation: %+v", p)
	}
}

// Simulate a process that died after writing the instance record and before
// recording the transition from pending to creating in the run journal.
func TestWorkflowRestoreReservesOwnedPendingVisit(t *testing.T) {
	one := int32(1)
	svc, r := workflowKubeFixture(t, &fleetgrpc.KubeCluster{AutomationFireInterval: "0s", AutomationMaxPerAgent: &one})
	// The restore must reconstruct reservations before any workers start.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.bgCtx = ctx
	if err := state.Update(func(st *state.State) error {
		return st.Fleets["alpha"].AddInstance(&fleet.Instance{Name: r.Visits[0].Instance, Status: fleet.StatusRunning, CreatedAt: time.Now(), Backend: fleet.BackendKubernetes, KubeCluster: r.Agents["reviewer"].KubeCluster, KubeKey: "abcdefgh", WorkflowRun: r.ID, Automated: true})
	}); err != nil {
		t.Fatal(err)
	}
	svc.restoreWorkflows()
	l := svc.limiter()
	l.mu.Lock()
	mark := l.starts[startKey("alpha", "pr", r.Agents["reviewer"].KubeCluster)]
	l.mu.Unlock()
	if mark.firing != r.firingID() || mark.at.IsZero() {
		t.Fatalf("restored firing interval = %+v", mark)
	}
	p := l.plan(svc.runChecks(), loadScheduleState, []firingItem{{fleet: "alpha", trigger: fleet.Trigger{Name: "legacy", AgentNames: []string{"reviewer"}}}}, time.Now())[0]
	if len(p.queued) != 1 {
		t.Fatalf("already running workflow did not occupy restored slot: starts=%d queued=%d", len(p.start), len(p.queued))
	}
}
func TestWorkflowCreateDeadlineStartsAfterAdmission(t *testing.T) {
	one := int32(1)
	svc, r := workflowKubeFixture(t, &fleetgrpc.KubeCluster{AutomationFireInterval: "0s", AutomationMaxPerAgent: &one})
	v := r.Visits[0]
	v.Status = "creating"
	v.Started = time.Now().Add(-automationCreateTimeout - time.Second)
	now := time.Now()
	inst := &fleet.Instance{Name: v.Instance, CreatedAt: now, Status: fleet.StatusCreating, WorkflowRun: r.ID, Backend: fleet.BackendKubernetes}
	if err := svc.advanceVisit(r, &workflowObservation{visit: *v}, inst, visitShare{}); err != nil {
		t.Fatalf("freshly admitted instance after queue wait: %v", err)
	}
}
func TestWorkflowClusterQuotaIntervalAndLogin(t *testing.T) {
	svc, r := workflowKubeFixture(t, &fleetgrpc.KubeCluster{AutomationFireInterval: "30s", MaxInstances: 1})
	r2 := *r
	r2.ID = "99999999aaaaaaaa12345678"
	a := r.Agents["reviewer"]
	if err := state.Update(func(st *state.State) error {
		return st.Fleets["alpha"].AddInstance(&fleet.Instance{Name: "occupied", KubeCluster: a.KubeCluster, KubeKey: "abcdefgh", Status: fleet.StatusRunning})
	}); err != nil {
		t.Fatal(err)
	}
	why, err := svc.createWorkflowInstance(&r2, r2.Visits[0])
	if err != nil || !strings.Contains(why, "allows 1 instance") {
		t.Fatalf("quota reason=%q err=%v", why, err)
	}
	if err := state.Update(func(st *state.State) error { st.Fleets["alpha"].Instances = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	lim := svc.limiter()
	lim.starts[startKey("alpha", "pr", a.KubeCluster)] = startMark{at: time.Now(), firing: 42}
	why, err = svc.createWorkflowInstance(&r2, r2.Visits[0])
	if err != nil || !strings.Contains(why, "automation_fire_interval") {
		t.Fatalf("interval reason=%q err=%v", why, err)
	}
	a.Command = "claude"
	r2.Agents["reviewer"] = a
	why, err = svc.createWorkflowInstance(&r2, r2.Visits[0])
	if err == nil || !strings.Contains(err.Error(), "log in") {
		t.Fatalf("login reason=%q err=%v", why, err)
	}
}
