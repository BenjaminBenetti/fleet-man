package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

func reviewFixture(t *testing.T) *workflowRun {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "plan", "examples", "review-brief.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := fleet.ParseWorkflow(b)
	if err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "112233445566778899aabbcc", Definition: w, Round: 1, Status: "running", Current: map[string]int{}, Returns: map[string]int32{}, Payload: json.RawMessage(`{"pr":42}`)}
	r.ready("", nil)
	return r
}

func TestWorkflowRejectLimitAndJoinedInputs(t *testing.T) {
	r := reviewFixture(t)
	for round := 1; round <= 3; round++ {
		entry := r.Visits[r.Current["summarize"]]
		if entry.Round != round {
			t.Fatal(entry)
		}
		if round > 1 {
			for key, stage := range map[string]string{"submission": "summarize", "code_review": "code_review", "test_review": "test_review", "review": "combine"} {
				var prev *workflowVisit
				for _, v := range r.Visits {
					if v.Stage == stage && v.Round == round-1 {
						prev = v
						break
					}
				}
				if prev == nil || !reflect.DeepEqual(entry.Inputs[key], prev.Output) {
					t.Fatalf("round %d lost %s", round, key)
				}
			}
		}
		r.published(entry, []byte(`{"summary":"submission"}`))
		r.published(r.Visits[r.Current["test_review"]], []byte(`{"test":"ok"}`))
		if _, early := r.Current["combine"]; early {
			t.Fatal("join dispatched with only one review")
		}
		r.published(r.Visits[r.Current["code_review"]], []byte(`{"code":"revise"}`))
		comb := r.Visits[r.Current["combine"]]
		if len(comb.Inputs) != 3 || comb.Round != round {
			t.Fatal(comb)
		}
		r.published(comb, []byte(`{"decision":"reject","feedback":"revision needed"}`))
	}
	if len(r.Visits) != 12 || r.Status != "needs_attention" || string(r.Result) != `{"decision":"reject","feedback":"revision needed"}` {
		t.Fatal(r)
	}
}

// Stages that read the trigger payload start together, whichever is the entry,
// and one that reads both their results waits for the two.
func TestWorkflowParallelStarts(t *testing.T) {
	w, err := fleet.ParseWorkflow([]byte(`
name: parallel
entry_stage: a
stages:
  a:
    agent: worker
    inputs: {event: run.trigger_payload}
    return_inputs: {again: previous.join.output}
  b:
    agent: worker
    inputs: {event: run.trigger_payload}
  join:
    agent: worker
    inputs: {a: stages.a.output, b: stages.b.output}
    switch_on: output.decision
    routes:
      accept: {finish: succeeded}
      reject: {return_to: a, max_returns: 1, on_limit: needs_attention}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate([]fleet.Agent{{Name: "worker"}}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "112233445566778899aabbcc", Definition: w, Round: 1, Status: "running", Current: map[string]int{}, Returns: map[string]int32{}, Payload: json.RawMessage(`{"pr":42}`)}
	r.ready("", nil)
	if len(r.Visits) != 2 || r.Visits[0].Stage != "a" || r.Visits[1].Stage != "b" || string(r.Visits[1].Inputs["event"]) != `{"pr":42}` {
		t.Fatalf("started %+v", r.Visits)
	}
	r.published(r.Visits[r.Current["b"]], []byte(`{"from":"b"}`))
	if _, early := r.Current["join"]; early || r.Status != "running" {
		t.Fatal("join dispatched with only one result")
	}
	r.published(r.Visits[r.Current["a"]], []byte(`{"from":"a1"}`))
	if v := r.Visits[r.Current["join"]]; string(v.Inputs["a"]) != `{"from":"a1"}` || string(v.Inputs["b"]) != `{"from":"b"}` {
		t.Fatalf("join reads %s", v.Inputs)
	}
	// A loop back to one start keeps the other's result.
	r.published(r.Visits[r.Current["join"]], []byte(`{"decision":"reject"}`))
	if v := r.Visits[r.Current["a"]]; v.Round != 2 || string(v.Inputs["again"]) != `{"decision":"reject"}` {
		t.Fatalf("returned to %+v", v)
	}
	r.published(r.Visits[r.Current["a"]], []byte(`{"from":"a2"}`))
	if v := r.Visits[r.Current["join"]]; string(v.Inputs["a"]) != `{"from":"a2"}` || string(v.Inputs["b"]) != `{"from":"b"}` {
		t.Fatalf("second join reads %s", v.Inputs)
	}
	r.published(r.Visits[r.Current["join"]], []byte(`{"decision":"accept"}`))
	if r.Status != "succeeded" || len(r.Visits) != 5 {
		t.Fatalf("%s after %d visits", r.Status, len(r.Visits))
	}
}

func TestWorkflowUnknownDecisionPreservesReview(t *testing.T) {
	r := reviewFixture(t)
	for _, stage := range []string{"summarize", "code_review", "test_review"} {
		r.published(r.Visits[r.Current[stage]], []byte(`{"ok":true}`))
	}
	v := r.Visits[r.Current["combine"]]
	r.published(v, []byte(`{"decision":false}`))
	if r.Status != "failed" || v.Status != "failed" || v.Error == "" || string(v.Output) != `{"decision":false}` || len(r.Visits) != 4 {
		t.Fatal(r)
	}
}

func TestWebhookDispatchSavesReviewRun(t *testing.T) {
	template := reviewFixture(t)
	trigger := fleet.Trigger{Name: "PR opened", Workflow: template.Definition.Name, Type: fleet.TriggerWebhook, WebhookName: "pr", FilterType: fleet.WebhookFilterRegex, Regex: "opened"}
	base, roots, svc := webhookStackWith(t, trigger)
	st, err := scheduleLoadState()
	if err != nil {
		t.Fatal(err)
	}
	f := st.Fleets["alpha"]
	f.Settings.Workflows = []fleet.Workflow{template.Definition}
	for _, stage := range template.Definition.Stages {
		f.Settings.Agents = append(f.Settings.Agents, fleet.Agent{Name: stage.Agent})
	}
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
	// Freeze the worker to inspect the exact journal handed over by the
	// real HTTPS gateway, webhook tunnel, receiver and scheduler.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.bgCtx = ctx
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	body := `{"action":"opened","pr":42}`
	resp, err := httpClient.Post(base+"/pr", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatal(resp.Status)
	}
	select {
	case batch := <-svc.triggerFires:
		svc.fireTriggerBatch(newScheduler(), batch, time.Now())
	case <-time.After(5 * time.Second):
		t.Fatal("webhook not dispatched")
	}
	ids, err := workflowIDs()
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	r, err := readWorkflowRun(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if r.Trigger != trigger.Name || r.Workflow != template.Definition.Name || len(r.Visits) != 1 || string(r.Visits[0].Inputs["event"]) != body {
		t.Fatal(r)
	}
}

func TestWorkflowRetriesInterruptedTeardown(t *testing.T) {
	isolateFleetDir(t)
	r := reviewFixture(t)
	r.Fleet = "alpha"
	v := r.Visits[0]
	r.finish("succeeded", v)
	inst := &fleet.Instance{Name: v.Instance, WorkflowRun: r.ID, Status: fleet.StatusDeleting}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}}}}); err != nil {
		t.Fatal(err)
	}
	s := newService()
	defer func(orig func(*service, string, string) error) { reapAutomationInstance = orig }(reapAutomationInstance)
	calls := 0
	reapAutomationInstance = func(_ *service, _, _ string) error { calls++; return nil }
	if done, err := s.advanceWorkflow(r); err != nil || done || calls != 1 {
		t.Fatal(done, calls, err)
	}
	j := s.jobs.start(s.bgCtx, fleetgrpc.JobKind_JOB_KIND_DESTROY_INSTANCE, r.Fleet, v.Instance, time.Now())
	defer s.jobs.finish(j.summary.JobId)
	if done, err := s.advanceWorkflow(r); err != nil || done || calls != 1 {
		t.Fatal("duplicate teardown", done, calls, err)
	}
}

func TestListWorkflowRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	finished := started.Add(time.Minute)
	save := func(id, fleetName, workflow string, change func(*workflowRun)) {
		t.Helper()
		r := &workflowRun{ID: id, Fleet: fleetName, Workflow: workflow, Status: "running", Started: started}
		change(r)
		if err := r.save(); err != nil {
			t.Fatal(err)
		}
	}
	save("000000000000000000000001", "one", "ship", func(r *workflowRun) {
		r.Visits = []*workflowVisit{{Stage: "plan", Status: "succeeded"}, {Stage: "test", Status: "running"}, {Stage: "build", Status: "pending"}, {Stage: "test", Status: "creating"}}
	})
	save("000000000000000000000002", "two", "ship", func(r *workflowRun) {
		r.Started, r.Finished = started.Add(time.Second), &finished
		r.Status, r.Failure = "failed", "no agent"
		r.Visits = []*workflowVisit{{Stage: "plan", Status: "pending"}}
	})
	save("000000000000000000000003", "two", "review", func(r *workflowRun) { r.Started = started.Add(2 * time.Second) })

	list := func(fleetName, workflow string) []*fleetgrpc.WorkflowRunSummary {
		t.Helper()
		res, err := (&service{}).ListWorkflowRuns(context.Background(), &fleetgrpc.ListWorkflowRunsRequest{Fleet: fleetName, Workflow: workflow})
		if err != nil {
			t.Fatal(err)
		}
		return res.GetRuns()
	}
	for _, tc := range []struct{ fleet, workflow, want string }{
		{"one", "", "one/ship"},
		{"two", "", "two/review two/ship"},
		{"two", "ship", "two/ship"},
		{"", "", "two/review two/ship one/ship"},
		{"", "ship", "two/ship one/ship"},
		{"three", "", ""},
	} {
		var got []string
		for _, r := range list(tc.fleet, tc.workflow) {
			got = append(got, r.GetFleet()+"/"+r.GetWorkflow())
		}
		if s := strings.Join(got, " "); s != tc.want {
			t.Errorf("runs of %q %q = %q, want %q", tc.fleet, tc.workflow, s, tc.want)
		}
	}
	if r := list("one", "")[0]; !reflect.DeepEqual(r.GetStages(), []string{"build", "test"}) || r.GetFinished() != "" {
		t.Errorf("a running run: stages %v, finished %q", r.GetStages(), r.GetFinished())
	}
	if r := list("two", "ship")[0]; r.GetFinished() != "2026-12-01T08:01:00Z" || r.GetFailure() != "no agent" || len(r.GetStages()) != 0 {
		t.Errorf("a failed run: %v", r)
	}
}
