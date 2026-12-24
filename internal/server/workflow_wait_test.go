package server

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Its start stage waits for the run it starts; a decision reads how it ended.
const waitWorkflowYAML = `
name: plan
entry_stage: next
stages:
  next:
    start: {workflow: build, wait: true}
    inputs: {event: run.trigger_payload}
  good:
    notify: {message: "{{built.result.build.tag}}"}
    inputs: {built: stages.next.output}
  bad:
    notify: {}
    inputs: {built: stages.next.output}
decisions:
  outcome:
    from: next
    field: status
    cases:
      succeeded: {to: good}
      failed: {to: bad}
      needs_attention: {to: bad}
      stopped: {finish: needs_attention}
`

// What it starts returns one of its two stages' results.
const returningYAML = `
name: build
entry_stage: build
returns: {build: stages.build.output, asked: run.trigger_payload}
stages:
  build:
    agent: worker
    inputs: {event: run.trigger_payload}
  noise:
    agent: worker
    inputs: {built: stages.build.output}
`

// waitingRun is a run whose start stage "next" waits, the run it waits for, and
// a service that plays neither's actor.
func waitingRun(t *testing.T, yaml string) (*service, *workflowRun, *workflowRun) {
	t.Helper()
	r := startingRun(t, yaml, returningYAML)
	svc := stillService(r, "next")
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	v := current(t, r, "next")
	if v.Status != "running" || v.Finished != nil || v.Output != nil || v.StartedRun != startedRunID(r.ID, "next", 1) {
		t.Fatalf("it should wait: %+v", v)
	}
	child, err := readWorkflowRun(v.StartedRun)
	if err != nil {
		t.Fatal(err)
	}
	return svc, reread(t, r), child
}

func awaited(t *testing.T, v *workflowVisit) awaitedRun {
	t.Helper()
	var out awaitedRun
	if err := json.Unmarshal(v.Output, &out); err != nil {
		t.Fatalf("%s %s: %v (%s)", v.Stage, v.Status, err, v.Error)
	}
	return out
}

func pass(t *testing.T, svc *service, r *workflowRun) (*workflowRun, bool) {
	t.Helper()
	done, err := svc.advanceWorkflow(r)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = readWorkflowRun(r.ID); err != nil {
		t.Fatal(err)
	}
	return r, done
}

// The stage is done once the run it started has ended, and its result is what
// that run's workflow returns, not its other stages' results.
func TestWorkflowStartStageWaits(t *testing.T) {
	svc, r, child := waitingRun(t, waitWorkflowYAML)
	child.published(current(t, child, "build"), []byte(`{"tag":"v7"}`))
	child = reread(t, child)
	if r, _ = pass(t, svc, r); r.Status != "running" || current(t, r, "next").Status != "running" || len(runIDs(t)) != 2 {
		t.Fatalf("it went on before the run ended: %s, runs %v", r.Status, runIDs(t))
	}
	child.published(current(t, child, "noise"), []byte(`{"log":"a lot"}`))
	reread(t, child)
	r, _ = pass(t, svc, r)
	next := current(t, r, "next")
	got := awaited(t, next)
	if next.Status != "succeeded" || !next.Released || next.Decision != "succeeded" || got.Status != "succeeded" || got.RunID != child.ID || got.Workflow != "build" || got.Failure != "" {
		t.Fatalf("visit %+v, result %s", next, next.Output)
	}
	if string(got.Result) != `{"asked":{"event":{"number":7}},"build":{"tag":"v7"}}` || strings.Contains(string(next.Output), "a lot") {
		t.Fatalf("result %s", got.Result)
	}
	if r.Status != "succeeded" || len(r.Notifications) != 1 || r.Notifications[0].Message != "v7" {
		t.Fatalf("run %s %s, said %+v", r.Status, r.Failure, r.Notifications)
	}
}

// However the run ends, the stage is done and the decision reads how.
func TestWorkflowStartStageWaitOutcomes(t *testing.T) {
	for name, tc := range map[string]struct {
		end     func(child *workflowRun)
		status  string
		failure string
		run     string
		stage   string
	}{
		"failed":          {func(c *workflowRun) { c.fail(c.Visits[0], os.ErrDeadlineExceeded) }, "failed", "stage build", "succeeded", "bad"},
		"needs_attention": {func(c *workflowRun) { c.finish("needs_attention", c.Visits[0]) }, "needs_attention", "", "succeeded", "bad"},
		"stopped":         {func(c *workflowRun) { c.end("stopped") }, "stopped", "", "needs_attention", ""},
	} {
		t.Run(name, func(t *testing.T) {
			svc, r, child := waitingRun(t, waitWorkflowYAML)
			tc.end(child)
			reread(t, child)
			r, _ = pass(t, svc, r)
			got := awaited(t, current(t, r, "next"))
			if got.Status != tc.status || !strings.Contains(got.Failure, tc.failure) || (tc.failure == "") != (got.Failure == "") {
				t.Fatalf("result %+v", got)
			}
			if r.Status != tc.run {
				t.Fatalf("run %s: %s", r.Status, r.Failure)
			}
			if tc.stage != "" {
				current(t, r, tc.stage)
			}
		})
	}
}

// A workflow that returns nothing by name ends with the result of the stage
// that ended the run, as ever.
func TestWorkflowResultWithoutReturns(t *testing.T) {
	r := startingRun(t, strings.Replace(returningYAML, "returns: {build: stages.build.output, asked: run.trigger_payload}\n", "", 1))
	r.published(current(t, r, "build"), []byte(`{"tag":"v7"}`))
	r.published(current(t, r, "noise"), []byte(`{"log":"x"}`))
	if r.Status != "succeeded" || string(r.Result) != `{"log":"x"}` {
		t.Fatalf("run %s, result %s", r.Status, r.Result)
	}
}

// What did not run is left out of what a run returns.
func TestWorkflowReturnsOnlyWhatRan(t *testing.T) {
	r := startingRun(t, strings.Replace(returningYAML, "asked: run.trigger_payload", "noise: stages.noise.output", 1))
	r.published(current(t, r, "build"), []byte(`{"tag":"v7"}`))
	r.fail(current(t, r, "noise"), os.ErrClosed)
	if r.Status != "failed" || string(r.Result) != `{"build":{"tag":"v7"}}` {
		t.Fatalf("run %s, result %s", r.Status, r.Result)
	}
}

// A run that is over stops the one it waited for, and its actor stays until
// that one has stopped.
func TestWorkflowStopStopsTheAwaitedRun(t *testing.T) {
	svc, r, child := waitingRun(t, waitWorkflowYAML)
	if err := os.WriteFile(workflowStopPath(r.ID), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, done := pass(t, svc, r)
	if r.Status != "stopped" || done || current(t, r, "next").Released {
		t.Fatalf("run %s, done %v", r.Status, done)
	}
	if err := stopRequested(child); err != nil || child.Status != "stopped" {
		t.Fatalf("child %s, %v", child.Status, err)
	}
	r, done = pass(t, svc, r)
	if !done || !current(t, r, "next").Released {
		t.Fatalf("done %v, visit %+v", done, current(t, r, "next"))
	}
	if _, err := os.Stat(workflowStopPath(child.ID)); !os.IsNotExist(err) {
		t.Fatalf("a stop request is left: %v", err)
	}
}

// A daemon that stopped right after the start, before it noted the run, still
// stops it with the run that waits.
func TestWorkflowStopStopsAnAwaitedRunNotNoted(t *testing.T) {
	svc, r, child := waitingRun(t, waitWorkflowYAML)
	v := current(t, r, "next")
	v.StartedRun, v.Status = "", "pending"
	r.end("stopped")
	r = reread(t, r)
	if _, done := pass(t, svc, r); done {
		t.Fatal("done while the run it started goes on")
	}
	if _, err := os.Stat(workflowStopPath(child.ID)); err != nil {
		t.Fatalf("no stop request: %v", err)
	}
}

// One whose journal cannot be read is asked to stop later: the run's own
// instances go meanwhile.
func TestWorkflowUnreadableAwaitedRunHoldsUpNoCleanup(t *testing.T) {
	svc, r, child := waitingRun(t, strings.Replace(waitWorkflowYAML, "  good:", "  side:\n    agent: worker\n    inputs: {event: run.trigger_payload}\n  good:", 1))
	blockedStart(t, r, "next")
	name := current(t, r, "side").Instance
	if err := state.Update(func(st *state.State) error {
		st.Fleets["alpha"].Instances = []*fleet.Instance{{Name: name, WorkflowRun: r.ID, Status: fleet.StatusRunning}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	orig := reapAutomationInstance
	defer func() { reapAutomationInstance = orig }()
	var reaped []string
	reapAutomationInstance = func(_ *service, _, name string) error { reaped = append(reaped, name); return nil }
	r.end("stopped")
	r, done := pass(t, svc, reread(t, r))
	if done || !slices.Contains(reaped, name) || current(t, r, "next").Released {
		t.Fatalf("done %v, reaped %v", done, reaped)
	}
	reread(t, child)
	pass(t, svc, r)
	if _, err := os.Stat(workflowStopPath(child.ID)); err != nil {
		t.Fatalf("not asked once it can be read: %v", err)
	}
}

// Another stage that fails the run, too.
func TestWorkflowFailureStopsTheAwaitedRun(t *testing.T) {
	svc, r, child := waitingRun(t, strings.Replace(waitWorkflowYAML, "  good:", "  side:\n    agent: worker\n    inputs: {event: run.trigger_payload}\n  good:", 1))
	r.fail(current(t, r, "side"), os.ErrClosed)
	r = reread(t, r)
	orig := reapAutomationInstance
	defer func() { reapAutomationInstance = orig }()
	reapAutomationInstance = func(*service, string, string) error { return nil }
	r, _ = pass(t, svc, r)
	if _, err := os.Stat(workflowStopPath(child.ID)); err != nil || r.Status != "failed" || current(t, r, "next").Status != "cancelled" {
		t.Fatalf("run %s, stop request: %v", r.Status, err)
	}
}

// The stage timeout bounds the wait, and the run it waited for is stopped.
func TestWorkflowStartStageWaitTimesOut(t *testing.T) {
	svc, r, child := waitingRun(t, waitWorkflowYAML)
	current(t, r, "next").Started = time.Now().Add(-13 * time.Hour)
	r, _ = pass(t, svc, reread(t, r))
	if r.Status != "failed" || !strings.Contains(r.Failure, "did not end within 12h") {
		t.Fatalf("run %s: %s", r.Status, r.Failure)
	}
	if _, err := os.Stat(workflowStopPath(child.ID)); err != nil {
		t.Fatalf("no stop request: %v", err)
	}
}

// The run it waits for is not started again when its journal is gone.
func TestWorkflowStartStageAwaitedRunGone(t *testing.T) {
	svc, r, child := waitingRun(t, waitWorkflowYAML)
	if err := os.Remove(workflowDir() + "/" + child.ID + ".json"); err != nil {
		t.Fatal(err)
	}
	r, done := pass(t, svc, r)
	if r.Status != "failed" || !strings.Contains(r.Failure, "is gone") || strings.Contains(r.Failure, "rpc error") || !done || len(runIDs(t)) != 1 {
		t.Fatalf("run %s: %s, done %v, runs %v", r.Status, r.Failure, done, runIDs(t))
	}
}

// Decided again in a later round, it waits for another run.
func TestWorkflowStartStageWaitsAgainInALaterRound(t *testing.T) {
	yaml := strings.Replace(waitWorkflowYAML, "failed: {to: bad}", "failed: {return_to: next, max_returns: 1, on_limit: failed}", 1)
	svc, r, first := waitingRun(t, yaml)
	first.fail(first.Visits[0], os.ErrClosed)
	reread(t, first)
	r, _ = pass(t, svc, r)
	v := current(t, r, "next")
	if r.Round != 2 || v.StartedRun != startedRunID(r.ID, "next", 2) || v.Status != "running" || r.Status != "running" {
		t.Fatalf("round %d, visit %+v", r.Round, v)
	}
}

// A daemon that starts again goes on waiting, and still stops the run that a
// stopped run waited for.
func TestWorkflowRestoreOfAWait(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		_, r, child := waitingRun(t, waitWorkflowYAML)
		if stopped {
			r.end("stopped")
			reread(t, r)
		} else {
			child.finish("succeeded", child.Visits[0])
			reread(t, child)
		}
		svc := newService()
		ctx, cancel := context.WithCancel(context.Background())
		svc.bgCtx = ctx
		// The test plays the started run's actor: its instance is not created.
		svc.workflowWorkers = map[string]bool{child.ID: true}
		svc.restoreWorkflows()
		if stopped {
			for deadline := time.Now().Add(20 * time.Second); child.Status == "running" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if err := stopRequested(child); err != nil {
					t.Fatal(err)
				}
			}
			if child.Status != "stopped" {
				t.Fatal("the restarted daemon did not stop it")
			}
		} else if r = waitForRun(t, r.ID); r.Status != "succeeded" {
			t.Fatalf("run %s: %s", r.Status, r.Failure)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			svc.workflowMu.Lock()
			left := slices.Collect(maps.Keys(svc.workflowWorkers))
			svc.workflowMu.Unlock()
			if len(left) == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("actors left: %v", left)
			}
		}
		cancel()
	}
}

// A run that only waits goes on by itself: another run of its workflow may not
// pass the memory limit as if nothing would free memory.
func TestWorkflowWaitCountsAsProgress(t *testing.T) {
	_, r, _ := waitingRun(t, waitWorkflowYAML)
	if !runInProgress(r) {
		t.Fatal("a waiting run should be in progress")
	}
	current(t, r, "next").StartedRun = ""
	current(t, r, "next").Status = "pending"
	if runInProgress(r) {
		t.Fatal("one that has not started its run is not")
	}
}

// Saving a fleet's settings refuses workflows that would wait for each other.
func TestSettingsRefuseAWaitLoop(t *testing.T) {
	isolateFleetDir(t)
	flow := func(name, target string) fleet.Workflow {
		return fleet.Workflow{Name: name, EntryStage: "go", Stages: map[string]fleet.WorkflowStage{"go": {Start: &fleet.WorkflowStart{Workflow: target, Wait: true}, Inputs: map[string]string{"e": "run.trigger_payload"}}}}
	}
	_, err := normalizeFleetSettings(fleet.FleetSettings{Workflows: []fleet.Workflow{flow("a", "b"), flow("b", "a")}})
	if err == nil || !strings.Contains(err.Error(), "wait for itself (a → b → a)") {
		t.Fatalf("saved: %v", err)
	}
}
