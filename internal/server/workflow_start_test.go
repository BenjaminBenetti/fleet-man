package server

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// A plan that is approved starts another workflow; a stage after the start
// stage reads which run that is, and may send the run back for another round.
const startWorkflowYAML = `
name: plan
entry_stage: review
stages:
  review:
    agent: worker
    inputs: {event: run.trigger_payload}
  next:
    start: {workflow: build}
    inputs: {plan: stages.review.output, event: run.trigger_payload}
  check:
    agent: worker
    inputs: {started: stages.next.output}
decisions:
  verdict:
    from: review
    field: verdict
    cases:
      approved: {to: next}
      dropped: {finish: succeeded}
  more:
    from: check
    field: more
    cases:
      again: {return_to: review, max_returns: 1, on_limit: succeeded}
      done: {finish: succeeded}
`

// buildWorkflowYAML is what it starts: a workflow that needs no instance.
const buildWorkflowYAML = `
name: build
entry_stage: tell
stages:
  tell:
    notify: {}
    inputs: {event: run.trigger_payload}
`

func setWorkflows(t *testing.T, yamls ...string) {
	t.Helper()
	var ws []fleet.Workflow
	for _, y := range yamls {
		w, err := fleet.ParseWorkflow([]byte(y))
		if err != nil {
			t.Fatal(err)
		}
		ws = append(ws, w)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Agents: []fleet.Agent{sharedWorker}, Workflows: ws}}}}); err != nil {
		t.Fatal(err)
	}
}

// startingRun is a run of the first workflow, as its actor reads it, in a
// fleet that has them all.
func startingRun(t *testing.T, yaml string, others ...string) *workflowRun {
	t.Helper()
	r := notifyRun(t, yaml)
	setWorkflows(t, append([]string{yaml}, others...)...)
	return reread(t, r)
}

// reread saves r and reads it back, as each pass of its actor does.
func reread(t *testing.T, r *workflowRun) *workflowRun {
	t.Helper()
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	r, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// stillService is a service whose runs' actors, those of the runs that r's
// stage starts in its first rounds, are played by the test.
func stillService(r *workflowRun, stage string) *service {
	svc := newService()
	svc.workflowWorkers = map[string]bool{}
	for round := 1; round < 4; round++ {
		svc.workflowWorkers[startedRunID(r.ID, stage, round)] = true
	}
	return svc
}

func runIDs(t *testing.T) []string {
	t.Helper()
	ids, err := workflowIDs()
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// startedBy is the run a start stage's visit says it started.
func startedBy(t *testing.T, v *workflowVisit) *workflowRun {
	t.Helper()
	var out map[string]string
	if err := json.Unmarshal(v.Output, &out); err != nil {
		t.Fatalf("%s: %v (%s)", v.Stage, err, v.Error)
	}
	child, err := readWorkflowRun(out["run_id"])
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out["workflow"] != child.Workflow {
		t.Fatalf("result %s", v.Output)
	}
	return child
}

func waitForRun(t *testing.T, id string) *workflowRun {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if r, err := readWorkflowRun(id); err == nil && r.Status != "running" {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s did not end", id)
		}
	}
}

func TestWorkflowStartStageStartsAnother(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	svc := stillService(r, "next")
	r.published(current(t, r, "review"), []byte(`{"verdict":"approved","files":["a.go"]}`))
	next := current(t, r, "next")
	if next.Instance != "" || next.Session != "" || next.Status != "pending" {
		t.Fatalf("a start stage runs nowhere: %+v", next)
	}
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	child := startedBy(t, next)
	if next.Status != "succeeded" || !next.Released || child.ID != startedRunID(r.ID, "next", 1) {
		t.Fatalf("next %+v output %s", next, next.Output)
	}
	if got, want := string(child.Payload), `{"event":{"number":7},"plan":{"verdict":"approved","files":["a.go"]}}`; got != want {
		t.Fatalf("payload %s, want %s", got, want)
	}
	if want := (workflowStarter{RunID: r.ID, Workflow: "plan", Stage: "next", Round: 1}); child.StartedBy == nil || *child.StartedBy != want || child.Depth != 2 {
		t.Fatalf("started by %+v, depth %d", child.StartedBy, child.Depth)
	}
	if child.Workflow != "build" || child.Fleet != "alpha" || child.Status != "running" || child.Trigger != "" {
		t.Fatalf("child %+v", child)
	}
	// The stage after it reads which run it is, and the journal has it.
	if after := current(t, r, "check"); string(after.Inputs["started"]) != string(next.Output) || after.Instance != "wf-"+r.ID {
		t.Fatalf("the stage after it: %+v", after)
	}
	kept, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(current(t, kept, "next").Output) != string(next.Output) || kept.StartedBy != nil || kept.Depth != 1 {
		t.Fatalf("journal %+v", kept)
	}
	// Clients see the link in the run.
	stream := &snapshotStream{}
	if err := svc.GetWorkflowRun(&fleetgrpc.GetWorkflowRunRequest{Fleet: "alpha", RunId: child.ID}, stream); err != nil {
		t.Fatal(err)
	}
	var shown struct {
		StartedBy map[string]any `json:"started_by"`
		Depth     int            `json:"depth"`
	}
	if err := json.Unmarshal(stream.buf, &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Depth != 2 || len(shown.StartedBy) != 4 || shown.StartedBy["run_id"] != r.ID || shown.StartedBy["workflow"] != "plan" || shown.StartedBy["stage"] != "next" || shown.StartedBy["round"] != 1.0 {
		t.Fatalf("shown %+v", shown)
	}
	// Done once: another pass starts nothing more.
	if _, err := svc.agentlessStages(r); err != nil || len(runIDs(t)) != 2 {
		t.Fatalf("again: %v, runs %v", err, runIDs(t))
	}
}

// The case that does not lead to it starts nothing.
func TestWorkflowStartStageOnlyOnItsCase(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	svc := stillService(r, "next")
	r.published(current(t, r, "review"), []byte(`{"verdict":"dropped"}`))
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	if ids := runIDs(t); r.Status != "succeeded" || len(ids) != 1 {
		t.Fatalf("run %s, runs %v", r.Status, ids)
	}
}

// A daemon that stops once the new run is saved, before the run that started
// it is, finds the new run again, though its workflow is gone by then.
func TestWorkflowStartStageReplayStartsOnce(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	r.published(current(t, r, "review"), []byte(`{"verdict":"approved"}`))
	r = reread(t, r)
	before, err := os.ReadFile(filepath.Join(workflowDir(), r.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stillService(r, "next").agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	child := startedBy(t, current(t, r, "next"))

	if err := os.WriteFile(filepath.Join(workflowDir(), r.ID+".json"), before, 0o600); err != nil {
		t.Fatal(err)
	}
	setWorkflows(t, startWorkflowYAML)
	if r, err = readWorkflowRun(r.ID); err != nil {
		t.Fatal(err)
	}
	svc, _, cleanup := newTestServer(t)
	defer cleanup()
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	if again := startedBy(t, current(t, r, "next")); again.ID != child.ID || !again.Started.Equal(child.Started) || r.Status != "running" {
		t.Fatalf("run %s %s, started %+v, first %+v", r.Status, r.Failure, again, child)
	}
	if ids := runIDs(t); len(ids) != 2 {
		t.Fatalf("runs %v", ids)
	}
	// It is followed from there, to its end.
	if done := waitForRun(t, child.ID); done.Status != "succeeded" {
		t.Fatalf("child %s: %s", done.Status, done.Failure)
	}
}

// Reached again in a later round, it starts another run.
func TestWorkflowStartStageStartsAgainInALaterRound(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	svc := stillService(r, "next")
	var children []*workflowRun
	for range 2 {
		r.published(current(t, r, "review"), []byte(`{"verdict":"approved"}`))
		if _, err := svc.agentlessStages(r); err != nil {
			t.Fatal(err)
		}
		children = append(children, startedBy(t, current(t, r, "next")))
		r.published(current(t, r, "check"), []byte(`{"more":"again"}`))
	}
	if children[0].ID == children[1].ID || children[0].StartedBy.Round != 1 || children[1].StartedBy.Round != 2 || len(runIDs(t)) != 3 {
		t.Fatalf("started %+v and %+v", children[0].StartedBy, children[1].StartedBy)
	}
}

// A run that cannot be started ends the run as failed, and says why.
func TestWorkflowStartStageFailure(t *testing.T) {
	brokenYAML := strings.Replace(buildWorkflowYAML, "notify: {}", "agent: gone", 1)
	big := `{"verdict":"approved","text":"` + strings.Repeat("x", maxWebhookBodySize) + `"}`
	for _, tc := range []struct {
		name   string
		others []string
		result string
		depth  int
		want   string
	}{
		{"missing workflow", nil, `{"verdict":"approved"}`, 1, `stage next (round 1): start workflow "build": workflow "build" not found`},
		{"invalid workflow", []string{brokenYAML}, `{"verdict":"approved"}`, 1, `gone`},
		{"input too large", []string{buildWorkflowYAML}, big, 1, `at most 1 MiB`},
		{"chain too long", []string{buildWorkflowYAML}, `{"verdict":"approved"}`, fleet.MaxWorkflowChain, `at most 10`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := startingRun(t, startWorkflowYAML, tc.others...)
			r.Depth = tc.depth
			r.published(current(t, r, "review"), []byte(tc.result))
			if _, err := stillService(r, "next").agentlessStages(r); err != nil {
				t.Fatal(err)
			}
			kept, err := readWorkflowRun(r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if kept.Status != "failed" || !strings.Contains(kept.Failure, tc.want) || strings.Contains(kept.Failure, "rpc error") || current(t, kept, "next").Status != "failed" {
				t.Fatalf("run %s: %s", kept.Status, kept.Failure)
			}
			if ids := runIDs(t); len(ids) != 1 {
				t.Fatalf("runs %v", ids)
			}
		})
	}
}

// What may pass is tried again: the run goes on, and what its other stages
// said is kept, and said once.
func TestWorkflowStartStageRetries(t *testing.T) {
	r := startingRun(t, `
name: both
entry_stage: next
stages:
  next:
    start: {workflow: build}
    inputs: {event: run.trigger_payload}
  tell:
    notify: {}
    inputs: {event: run.trigger_payload}
`, buildWorkflowYAML)
	svc := stillService(r, "next")
	file := filepath.Join(state.FleetDir(), "state.json")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if r, err = readWorkflowRun(r.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.advanceWorkflow(r); err == nil {
			t.Fatal("unreadable state was taken")
		}
	}
	if r, err = readWorkflowRun(r.ID); err != nil {
		t.Fatal(err)
	}
	next := current(t, r, "next")
	if !strings.HasPrefix(next.Waiting, `cannot start workflow "build" yet: `) || heldForMemory(next) || r.summary().GetWaiting() != "" {
		t.Fatalf("waiting %q, the run's %q", next.Waiting, r.summary().GetWaiting())
	}
	if r.Status != "running" || next.Finished != nil || len(r.Notifications) != 1 || len(runIDs(t)) != 1 {
		t.Fatalf("run %s %s, notifications %+v", r.Status, r.Failure, r.Notifications)
	}
	drainHub(svc.hub)
	if n := svc.hub.workflowNotes.GetNotifications(); len(n) != 1 {
		t.Fatalf("pushed %v", n)
	}
	if err := os.WriteFile(file, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := svc.advanceWorkflow(r); err != nil || !done || r.Status != "succeeded" || len(r.Notifications) != 1 {
		t.Fatalf("done %v, %v: run %s %s", done, err, r.Status, r.Failure)
	}
	if next = current(t, r, "next"); next.Waiting != "" {
		t.Fatalf("started, and waiting %q", next.Waiting)
	}
	startedBy(t, next)
}

// blockedStart makes the journal of the run r's stage starts unreadable, so
// that the start is tried again and again, and returns its path.
func blockedStart(t *testing.T, r *workflowRun, stage string) string {
	t.Helper()
	file := filepath.Join(workflowDir(), startedRunID(r.ID, stage, 1)+".json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// stubCreates has instances created by a stub that takes until the test ends,
// and returns the names of those asked for.
func stubCreates(t *testing.T, svc *service) func() []string {
	t.Helper()
	orig := jobRunCreate
	done := make(chan struct{})
	var mu sync.Mutex
	var names []string
	jobRunCreate = func(_ context.Context, _, instance, _, _ string, _ bool, _ fleet.BackendType) error {
		mu.Lock()
		names = append(names, instance)
		mu.Unlock()
		<-done
		return nil
	}
	t.Cleanup(func() {
		close(done)
		for _, s := range svc.jobs.summaries() {
			<-svc.jobs.get(s.JobId).exited
		}
		jobRunCreate = orig
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(names)
	}
}

// An unreadable journal of the run it started is neither replaced nor taken
// for a failure. The stage says what it waits on, and the run's other stages
// go on, their deadlines too.
func TestWorkflowStartStageRetryHoldsUpNothingElse(t *testing.T) {
	r := startingRun(t, `
name: both
entry_stage: next
stages:
  next:
    start: {workflow: build}
    inputs: {event: run.trigger_payload}
  work:
    agent: worker
    inputs: {event: run.trigger_payload}
`, buildWorkflowYAML)
	svc := stillService(r, "next")
	stubCreates(t, svc)
	child := blockedStart(t, r, "next")
	pass := func() os.FileInfo {
		t.Helper()
		var err error
		if r, err = readWorkflowRun(r.ID); err != nil {
			t.Fatal(err)
		}
		if done, err := svc.advanceWorkflow(r); err == nil || done {
			t.Fatalf("done %v, %v", done, err)
		}
		if r, err = readWorkflowRun(r.ID); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(child); err != nil || string(b) != "{" {
			t.Fatalf("the started run's journal: %q, %v", b, err)
		}
		info, err := os.Stat(filepath.Join(workflowDir(), r.ID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	first := pass()
	next, work := current(t, r, "next"), current(t, r, "work")
	if r.Status != "running" || next.Status != "pending" || !strings.HasPrefix(next.Waiting, `cannot start workflow "build" yet: `) || r.summary().GetWaiting() != "" {
		t.Fatalf("run %s %s, next %+v", r.Status, r.Failure, next)
	}
	if work.Status != "creating" {
		t.Fatalf("the other stage: %+v", work)
	}
	// Nothing new: the journal is not written again.
	if again := pass(); !os.SameFile(first, again) {
		t.Fatal("the journal was saved though nothing changed")
	}
	current(t, r, "work").Started = time.Now().Add(-1000 * time.Hour)
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	pass()
	if next := current(t, r, "next"); r.Status != "failed" || !strings.Contains(r.Failure, "stage work") || next.Status != "cancelled" || next.Waiting != "" {
		t.Fatalf("run %s %s, next %+v", r.Status, r.Failure, next)
	}
}

// Stopping a run whose start is being tried again cancels the start.
func TestWorkflowStopCancelsAStartBeingRetried(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	svc := stillService(r, "next")
	r.published(current(t, r, "review"), []byte(`{"verdict":"approved"}`))
	r = reread(t, r)
	child := blockedStart(t, r, "next")
	if _, err := svc.advanceWorkflow(r); err == nil || current(t, r, "next").Waiting == "" {
		t.Fatalf("%v: %+v", err, current(t, r, "next"))
	}
	// It could start now, but for the stop.
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workflowStopPath(r.ID), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	if r, err = readWorkflowRun(r.ID); err != nil {
		t.Fatal(err)
	}
	if next := current(t, r, "next"); r.Status != "stopped" || next.Status != "cancelled" || next.Waiting != "" {
		t.Fatalf("run %s, next %+v", r.Status, next)
	}
	if ids := runIDs(t); len(ids) != 1 {
		t.Fatalf("runs %v", ids)
	}
}

// A daemon that starts again follows both runs, and the starting one, whose
// journal is from before the start, takes the other for its own.
func TestWorkflowRestoreTakesTheStartedRun(t *testing.T) {
	r := startingRun(t, `
name: hand
entry_stage: next
stages:
  next:
    start: {workflow: work}
    inputs: {event: run.trigger_payload}
`, `
name: work
entry_stage: work
stages:
  work:
    agent: worker
    inputs: {event: run.trigger_payload}
`)
	before, err := os.ReadFile(filepath.Join(workflowDir(), r.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stillService(r, "next").agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	child := startedBy(t, current(t, r, "next"))
	if err := os.WriteFile(filepath.Join(workflowDir(), r.ID+".json"), before, 0o600); err != nil {
		t.Fatal(err)
	}

	svc := newService()
	ctx, cancel := context.WithCancel(context.Background())
	svc.bgCtx = ctx
	creates := stubCreates(t, svc)
	tracked := func() []string {
		svc.workflowMu.Lock()
		defer svc.workflowMu.Unlock()
		return slices.Sorted(maps.Keys(svc.workflowWorkers))
	}
	// Runs before the stub's: no actor is left when it goes.
	t.Cleanup(func() {
		cancel()
		for len(tracked()) > 0 {
			time.Sleep(10 * time.Millisecond)
		}
	})
	svc.restoreWorkflows()
	r = waitForRun(t, r.ID)
	if r.Status != "succeeded" || startedBy(t, current(t, r, "next")).ID != child.ID || len(runIDs(t)) != 2 {
		t.Fatalf("run %s %s, runs %v", r.Status, r.Failure, runIDs(t))
	}
	for deadline := time.Now().Add(20 * time.Second); !slices.Equal(tracked(), []string{child.ID}) || len(creates()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("tracked %v, creates %v", tracked(), creates())
		}
	}
	if got := creates(); !slices.Equal(got, []string{"wf-" + child.ID}) {
		t.Fatalf("creates %v", got)
	}
	if now, err := readWorkflowRun(child.ID); err != nil || !now.Started.Equal(child.Started) || now.Status != "running" {
		t.Fatalf("the started run %+v, %v", now, err)
	}
}

// Stopping the run leaves the one it started alone.
func TestWorkflowStopLeavesTheStartedRun(t *testing.T) {
	r := startingRun(t, startWorkflowYAML, buildWorkflowYAML)
	svc := stillService(r, "next")
	r.published(current(t, r, "review"), []byte(`{"verdict":"approved"}`))
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	child := startedBy(t, current(t, r, "next"))
	if err := os.WriteFile(workflowStopPath(r.ID), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.advanceWorkflow(r); err != nil {
		t.Fatal(err)
	}
	if now := startedBy(t, current(t, r, "next")); r.Status != "stopped" || now.Status != "running" || now.ID != child.ID {
		t.Fatalf("run %s, child %s", r.Status, now.Status)
	}
}

// Either kind of stage without an agent may make the other ready: one pass
// does them all.
func TestWorkflowStartAndNotifyFollowEachOther(t *testing.T) {
	r := startingRun(t, `
name: chain
entry_stage: before
stages:
  before:
    notify: {message: "starting"}
    inputs: {event: run.trigger_payload}
  astart:
    start: {workflow: build}
    inputs: {said: stages.before.output}
  after:
    notify: {message: "started {{run.workflow}}"}
    inputs: {run: stages.astart.output}
`, buildWorkflowYAML)
	svc := stillService(r, "astart")
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	if child := startedBy(t, current(t, r, "astart")); string(child.Payload) != `{"said":{"message":"starting"}}` {
		t.Fatalf("payload %s", child.Payload)
	}
	if r.Status != "succeeded" || len(r.Notifications) != 2 || r.Notifications[1].Message != "started build" {
		t.Fatalf("run %s %s, notifications %+v", r.Status, r.Failure, r.Notifications)
	}
	drainHub(svc.hub)
	if n := svc.hub.workflowNotes.GetNotifications(); len(n) != 2 {
		t.Fatalf("pushed %v", n)
	}
}

// Workflows may start each other in a cycle, here one that starts itself, up
// to the limit. None of it needs an instance, and a daemon that starts again
// has nothing left to follow.
func TestWorkflowStartChainIsBounded(t *testing.T) {
	isolateFleetDir(t)
	setWorkflows(t, `
name: again
entry_stage: next
stages:
  next:
    start: {workflow: again}
    inputs: {event: run.trigger_payload}
`)
	svc, _, cleanup := newTestServer(t)
	defer cleanup()
	id, err := svc.startWorkflow("alpha", "again", "", "", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for depth := 1; ; depth++ {
		r := waitForRun(t, id)
		if r.Depth != depth || (r.StartedBy == nil) != (depth == 1) || len(r.Visits) != 1 || r.Visits[0].Instance != "" || len(r.Agents) != 0 {
			t.Fatalf("run %d: depth %d, started by %+v, visits %+v, agents %v", depth, r.Depth, r.StartedBy, r.Visits, r.Agents)
		}
		if depth == fleet.MaxWorkflowChain {
			if r.Status != "failed" || !strings.Contains(r.Failure, "at most 10") {
				t.Fatalf("the last run %s: %s", r.Status, r.Failure)
			}
			break
		}
		if r.Status != "succeeded" {
			t.Fatalf("run %d %s: %s", depth, r.Status, r.Failure)
		}
		id = startedBy(t, r.Visits[0]).ID
	}
	if ids := runIDs(t); len(ids) != fleet.MaxWorkflowChain {
		t.Fatalf("%d runs", len(ids))
	}
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(st.Fleets["alpha"].Instances); n != 0 {
		t.Fatalf("%d instances", n)
	}
	again := newService()
	again.restoreWorkflows()
	again.workflowMu.Lock()
	defer again.workflowMu.Unlock()
	if n := len(again.workflowWorkers); n != 0 {
		t.Fatalf("finished runs are tracked: %d", n)
	}
}

// A run from before runs had a depth is a root.
func TestWorkflowRunWithoutADepthIsTheFirst(t *testing.T) {
	r := notifyRun(t, startWorkflowYAML)
	r.Depth = 0
	if r = reread(t, r); r.Depth != 1 {
		t.Fatalf("depth %d", r.Depth)
	}
}
