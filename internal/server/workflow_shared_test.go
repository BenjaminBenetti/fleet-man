package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/backendtest"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Two stages that start together, one on another deploy target, and a join
// that can send the run back to the first.
const sharedWorkflowYAML = `
name: shared
entry_stage: a
stages:
  a:
    agent: worker
    inputs: {event: run.trigger_payload}
  b:
    agent: cloud
    inputs: {event: run.trigger_payload}
  join:
    agent: worker
    inputs: {a: stages.a.output, b: stages.b.output}
    switch_on: output.decision
    routes:
      accept: {finish: succeeded}
      reject: {return_to: a, max_returns: 1, on_limit: needs_attention}
`

var (
	sharedWorker = fleet.Agent{Name: "worker"}
	sharedCloud  = fleet.Agent{Name: "cloud", Backend: fleet.BackendKubernetes, KubeCluster: "c1"}
)

func sharedRun(t *testing.T, shared bool) *workflowRun {
	t.Helper()
	w, err := fleet.ParseWorkflow([]byte(sharedWorkflowYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate([]fleet.Agent{sharedWorker, sharedCloud}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "00112233445566778899aabb", Fleet: "alpha", Workflow: w.Name, Status: "running", Round: 1, Payload: json.RawMessage(`{}`), Definition: w, Agents: map[string]fleet.Agent{"worker": sharedWorker, "cloud": sharedCloud}, Current: map[string]int{}, Returns: map[string]int32{}, SharedInstance: shared}
	r.ready("", nil)
	return r
}

type placed struct{ stage, instance, session string }

func placesOf(r *workflowRun) []placed {
	var out []placed
	for _, v := range r.Visits {
		out = append(out, placed{v.Stage, v.Instance, v.Session})
	}
	return out
}

// A run's stages share one instance per deploy target, each visit in a
// session named for its stage and round; with an instance per stage each
// visit gets its own, as before.
func TestWorkflowSharedInstancePlacesVisits(t *testing.T) {
	r := sharedRun(t, true)
	r.published(current(t, r, "a"), []byte(`{}`))
	r.published(current(t, r, "b"), []byte(`{}`))
	r.published(current(t, r, "join"), []byte(`{"decision":"reject"}`))
	r.published(current(t, r, "a"), []byte(`{}`))
	one, other := "wf-"+r.ID, "wf-"+r.ID+"-t2"
	want := []placed{{"a", one, "a-1"}, {"b", other, "b-1"}, {"join", one, "join-1"}, {"a", one, "a-2"}, {"join", one, "join-2"}}
	if got := placesOf(r); !reflect.DeepEqual(got, want) {
		t.Fatalf("shared visits\n got %v\nwant %v", got, want)
	}
	if got := r.sharedInstances(); !reflect.DeepEqual(got, []string{one, other}) {
		t.Fatalf("shared instances %v", got)
	}
	if v := r.Visits[3]; workflowVisitDir(v) != "/tmp/fleet-workflow-"+one+"-a-2" || workflowVisitSession(v) != one+"~a-2" {
		t.Fatalf("a's second visit uses %s, %s", workflowVisitDir(v), workflowVisitSession(v))
	}

	apart := sharedRun(t, false)
	if got := placesOf(apart); !reflect.DeepEqual(got, []placed{{"a", "wf-" + r.ID + "-1", ""}, {"b", "wf-" + r.ID + "-2", ""}}) || apart.sharedInstances() != nil {
		t.Fatalf("visits with instances of their own: %v", got)
	}
	if v := apart.Visits[0]; workflowVisitDir(v) != "/tmp/fleet-workflow-"+v.Instance || workflowVisitSession(v) != v.Instance+"~agent" {
		t.Fatalf("a visit with an instance of its own uses %s, %s", workflowVisitDir(v), workflowVisitSession(v))
	}
}

// Only the instance's creator creates or recovers it. Every visit fails once
// an instance stages ran in is gone, rather than starting over in a new one.
func TestWorkflowSharedInstanceCreatorRule(t *testing.T) {
	isolateFleetDir(t)
	svc := newService()
	r := sharedRun(t, true)
	v := r.Visits[0]
	interrupted := &fleet.Instance{Name: v.Instance, WorkflowRun: r.ID, Status: fleet.StatusFailed, Error: interruptedByRestart}
	for _, tc := range []struct {
		name    string
		inst    *fleet.Instance
		share   visitShare
		status  string
		waiting string
		err     string
	}{
		{"waits for the creator", nil, visitShare{}, "pending", "waiting for the run's instance " + v.Instance, ""},
		{"waits while the creator recovers it", interrupted, visitShare{}, "pending", "waiting for the run's instance " + v.Instance, ""},
		{"creator recovers it", interrupted, visitShare{creator: true}, "recovering", "recovering interrupted provisioning", ""},
		{"gone after a stage ran there", nil, visitShare{launched: true}, "pending", "", "the run's instance " + v.Instance + " is gone"},
		{"gone for the creator too", nil, visitShare{creator: true, launched: true}, "pending", "", "is gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observation := workflowObservation{visit: *v}
			err := svc.advanceVisit(r, &observation, tc.inst, tc.share)
			got := observation.visit
			if (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err %v, want %q", err, tc.err)
			}
			if got.Status != tc.status || got.Waiting != tc.waiting {
				t.Fatalf("status %q waiting %q", got.Status, got.Waiting)
			}
		})
	}
}

// Stages that start together create their shared instance once: the first
// creates it, the other waits for it, and both follow it once it exists.
func TestWorkflowSharedInstanceIsCreatedOnce(t *testing.T) {
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := fleet.ParseWorkflow([]byte(strings.ReplaceAll(sharedWorkflowYAML, "agent: cloud", "agent: worker")))
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Remote: "git@x:a.git", Settings: fleet.FleetSettings{Agents: []fleet.Agent{sharedWorker}, Workflows: []fleet.Workflow{w}}}}}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "00112233445566778899aabb", Fleet: "alpha", Workflow: w.Name, Status: "running", Round: 1, Payload: json.RawMessage(`{}`), Definition: w, Agents: map[string]fleet.Agent{"worker": sharedWorker}, Current: map[string]int{}, Returns: map[string]int32{}, SharedInstance: true}
	r.ready("", nil)
	svc := newService()
	orig := jobRunCreate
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
		jobRunCreate = orig
	}()
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	a, b := r.Visits[0], r.Visits[1]
	if r.Status != "running" || a.Status != "creating" || a.Created == nil || b.Status != "pending" || b.Created != nil || b.Waiting == "" {
		t.Fatalf("after the first pass: run %s %s; a %+v; b %+v", r.Status, r.Failure, a, b)
	}
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	if a.Status != "creating" || b.Status != "creating" || b.Waiting != "" || b.Created != nil {
		t.Fatalf("after the second pass: a %+v; b %+v", a, b)
	}
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Fleets["alpha"].Instances; len(got) != 1 || got[0].Name != "wf-"+r.ID || got[0].WorkflowRun != r.ID {
		t.Fatalf("instances %+v", got)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(creates, []string{"wf-" + r.ID}) {
		t.Fatalf("creates %v", creates)
	}
}

// A run in one instance on the stub backend: both stages run there, each in
// its own session; the session of a stage that published is ended while the
// run goes on, and the instance is destroyed once, when the run is over.
func TestWorkflowSharedInstanceOnStub(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the stub's commands run on this host; the launch script needs Linux tools")
	}
	for _, tool := range []string{"tmux", "python3", "bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	demo, err := filepath.Abs(filepath.Join("..", "..", "plan", "examples", "demo", "stage.py"))
	if err != nil {
		t.Fatal(err)
	}
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	stub := backendtest.NewStub(t)
	workspace := t.TempDir()
	up, err := stub.Up(workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := newService()
	svc.hub.backends = map[string]backend.Backend{backendCacheKeyFor(fleet.BackendDevcontainer, up.ContainerID): stub}
	origWrite, origReap := writeAutomationEventFile, reapAutomationInstance
	writeAutomationEventFile = func(_ *fleet.Instance, path string, data []byte) error { return os.WriteFile(path, data, 0o600) }
	var reaped []string
	reapAutomationInstance = func(_ *service, fleetName, name string) error {
		reaped = append(reaped, name)
		return state.Update(func(st *state.State) error {
			f := st.Fleets[fleetName]
			for i, inst := range f.Instances {
				if inst.Name == name {
					f.Instances = append(f.Instances[:i], f.Instances[i+1:]...)
					break
				}
			}
			return nil
		})
	}
	t.Cleanup(func() { writeAutomationEventFile, reapAutomationInstance = origWrite, origReap })

	// The agent stays after it publishes, as an interactive one does.
	agent := coordinatorAgent
	agent.Command = "python3 " + demo + " coordinator; sleep 60"
	w := visitWorkflow(t, "")
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Agents: []fleet.Agent{agent}, Workflows: []fleet.Workflow{w}}}}}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "aabbccddeeff00112233ccdd", Fleet: "alpha", Workflow: w.Name, Prompt: "Handle the visit request.", Status: "running", Started: time.Now().UTC(), Round: 1, Payload: json.RawMessage(readInput(t, "visit-book.json")), Definition: w, Agents: map[string]fleet.Agent{agent.Name: agent}, Current: map[string]int{}, Returns: map[string]int32{}, SharedInstance: true}
	r.ready("", nil)
	name := "wf-" + r.ID
	if err := state.Update(func(st *state.State) error {
		return st.Fleets["alpha"].AddInstance(&fleet.Instance{Name: name, Status: fleet.StatusRunning, Backend: fleet.BackendDevcontainer, ContainerID: up.ContainerID, WorkspaceDir: workspace, WorkflowRun: r.ID, Automated: true, CreatedAt: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	alive := func(session string) bool {
		out, err := stub.RunScript(up.ContainerID, "tmux has-session -t ="+session+" 2>/dev/null && printf up || printf gone")
		if err != nil {
			t.Fatal(err)
		}
		return out == "up"
	}
	t.Cleanup(func() {
		for _, v := range r.Visits {
			_ = os.RemoveAll(workflowVisitDir(v))
		}
	})
	stopped := false
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		done, err := svc.advanceWorkflow(r)
		if err != nil {
			t.Fatal(err)
		}
		if first := r.Visits[0]; !stopped && first.Released && r.Status == "running" {
			if alive(workflowVisitSession(first)) {
				t.Fatalf("%s's session outlived its visit", first.Stage)
			}
			stopped = true
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run still %s after 60s: %+v", r.Status, r.Visits)
		}
	}
	if r.Status != "succeeded" || !reflect.DeepEqual(stagesOf(r), []string{"classify", "schedule_visit"}) {
		t.Fatalf("run %s (%s), visits %v", r.Status, r.Failure, stagesOf(r))
	}
	if !stopped {
		t.Fatal("classify's session was not ended while the run went on")
	}
	for _, v := range r.Visits {
		if v.Instance != name || !v.Released || v.Status != "succeeded" {
			t.Fatalf("visit %+v", v)
		}
		if _, err := os.Stat(filepath.Join(workflowVisitDir(v), "context.json")); err != nil {
			t.Fatalf("%s has no context.json of its own: %v", v.Stage, err)
		}
	}
	if !reflect.DeepEqual(reaped, []string{name}) {
		t.Fatalf("reaped %v", reaped)
	}
	// The stub's destroy leaves tmux alone: the last stage's session is still
	// there, so the first one's ended because it was told to.
	if !alive(workflowVisitSession(r.Visits[1])) {
		t.Fatal("the last stage's session is gone too")
	}
}
