package server

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"google.golang.org/grpc"
)

var coordinatorAgent = fleet.Agent{Name: "coordinator", Command: fleet.DefaultAgentCommand, SystemPrompt: "You coordinate home visits for 'Elm & Co'.\nBe brief."}

func visitWorkflow(t *testing.T, extra string) fleet.Workflow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "plan", "examples", "visit-requests.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := fleet.ParseWorkflow(append(b, extra...))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate([]fleet.Agent{coordinatorAgent}); err != nil {
		t.Fatal(err)
	}
	return w
}

func decisionRun(w fleet.Workflow, payload string) *workflowRun {
	r := &workflowRun{ID: "aabbccddeeff00112233aabb", Fleet: "alpha", Workflow: w.Name, Prompt: "Handle the visit request from the website form.", Status: "running", Started: time.Now().UTC(), Round: 1, Payload: json.RawMessage(payload), Definition: w, Agents: map[string]fleet.Agent{"coordinator": coordinatorAgent}, Current: map[string]int{}, Returns: map[string]int32{}}
	r.ready("", nil)
	return r
}

func stagesOf(r *workflowRun) []string {
	var out []string
	for _, v := range r.Visits {
		out = append(out, v.Stage)
	}
	return out
}

func current(t *testing.T, r *workflowRun, stage string) *workflowVisit {
	t.Helper()
	i, ok := r.Current[stage]
	if !ok {
		t.Fatalf("%s has no visit; visits %v", stage, stagesOf(r))
	}
	return r.Visits[i]
}

// Each value starts exactly its own stage, or finishes the run, and never the
// other cases' stages.
func TestWorkflowDecisionTakesExactlyOneCase(t *testing.T) {
	for _, tc := range []struct {
		choice, branch string
		visits         []string
		skipped        []string
	}{
		{"book", "schedule_visit", []string{"classify", "schedule_visit"}, []string{"ask_for_details"}},
		{"clarify", "ask_for_details", []string{"classify", "ask_for_details"}, []string{"schedule_visit"}},
		{"archive", "", []string{"classify"}, nil},
	} {
		t.Run(tc.choice, func(t *testing.T) {
			r := decisionRun(visitWorkflow(t, ""), `{"message":"hello"}`)
			if !reflect.DeepEqual(stagesOf(r), []string{"classify"}) {
				t.Fatalf("started %v", stagesOf(r))
			}
			result := `{"next_step":"` + tc.choice + `","why":"test"}`
			r.published(current(t, r, "classify"), []byte(result))
			if !reflect.DeepEqual(stagesOf(r), tc.visits) || current(t, r, "classify").Decision != tc.choice {
				t.Fatalf("after %s: visits %v", tc.choice, stagesOf(r))
			}
			if tc.branch == "" {
				if r.Status != "succeeded" || string(r.Result) != result {
					t.Fatalf("archive: %s %s", r.Status, r.Result)
				}
				return
			}
			v := current(t, r, tc.branch)
			if string(v.Inputs["triage"]) != result || string(v.Inputs["request"]) != `{"message":"hello"}` || v.Round != 1 {
				t.Fatalf("branch inputs %s", v.Inputs)
			}
			if got := r.skippedStages(); !reflect.DeepEqual(got, tc.skipped) {
				t.Fatalf("skipped %v", got)
			}
			if r.Status != "running" {
				t.Fatal(r.Status)
			}
			r.published(v, []byte(`{"done":true}`))
			if r.Status != "succeeded" || len(r.Visits) != 2 || string(r.Result) != `{"done":true}` {
				t.Fatalf("%s after %v", r.Status, stagesOf(r))
			}
		})
	}
}

// A result without a valid value fails the deciding stage, names what was
// wrong and what was expected, and starts nothing.
func TestWorkflowDecisionRefusesAMissingOrUnknownValue(t *testing.T) {
	for _, tc := range []struct{ result, why string }{
		{`{}`, `the result has no field "next_step"`},
		{`{"next_step":3}`, `field "next_step" is 3, not a string`},
		{`{"next_step":null}`, `not a string`},
		{`{"next_step":"maybe"}`, `"maybe" is not one of its cases`},
		{`{"next_step":"BOOK"}`, `"BOOK" is not one of its cases`},
		{`{"next_step":" book"}`, `" book" is not one of its cases`},
		{`["book"]`, `result must be a JSON object`},
	} {
		r := decisionRun(visitWorkflow(t, ""), `{}`)
		v := current(t, r, "classify")
		r.published(v, []byte(tc.result))
		if r.Status != "failed" || v.Status != "failed" || len(r.Visits) != 1 || v.Decision != "" {
			t.Fatalf("%s: %s with visits %v", tc.result, r.Status, stagesOf(r))
		}
		if !strings.Contains(r.Failure, tc.why) {
			t.Errorf("%s: failure %q lacks %q", tc.result, r.Failure, tc.why)
		}
		if tc.result != `["book"]` && !strings.Contains(r.Failure, `stage classify (round 1): decision next_step on field "next_step"`) || tc.result != `["book"]` && !strings.Contains(r.Failure, `expected one of ["archive" "book" "clarify"]`) {
			t.Errorf("%s: failure %q", tc.result, r.Failure)
		}
	}
}

const followUps = `
  confirm:
    from: schedule_visit
    field: outcome
    cases:
      confirmed: {meaning: The visitor accepted a slot., finish: succeeded}
      reschedule: {meaning: No slot fits., return_to: classify, max_returns: 1, on_limit: failed}
`

// Decisions chain, a stage after a branch waits only for that branch, a
// skipped branch skips what reads it, and a return from a later decision goes
// back past the first one, bounded.
func TestWorkflowChainedDecisionsAndBoundedReturn(t *testing.T) {
	w := visitWorkflow(t, followUps)
	w.Stages["log"] = fleet.WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"triage": "stages.classify.output"}}
	w.Stages["notify"] = fleet.WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"reply": "stages.ask_for_details.output"}}
	s := w.Stages["classify"]
	s.ReturnInputs = map[string]string{"previous_visit": "previous.schedule_visit.output"}
	w.Stages["classify"] = s
	if err := w.Validate([]fleet.Agent{coordinatorAgent}); err != nil {
		t.Fatal(err)
	}

	// clarify: the unguarded reader of classify runs too; schedule_visit and
	// everything after it is skipped; notify follows ask_for_details.
	r := decisionRun(w, `{}`)
	r.published(current(t, r, "classify"), []byte(`{"next_step":"clarify"}`))
	if got := stagesOf(r); !reflect.DeepEqual(got, []string{"classify", "ask_for_details", "log"}) {
		t.Fatalf("visits %v", got)
	}
	if got := r.skippedStages(); !reflect.DeepEqual(got, []string{"schedule_visit"}) {
		t.Fatalf("skipped %v", got)
	}
	r.published(current(t, r, "ask_for_details"), []byte(`{"reply":"?"}`))
	r.published(current(t, r, "log"), []byte(`{}`))
	r.published(current(t, r, "notify"), []byte(`{}`))
	if r.Status != "succeeded" || len(r.Visits) != 4 {
		t.Fatalf("clarify run %s: %v", r.Status, stagesOf(r))
	}

	// book, then reschedule: back to classify for round 2 with the earlier
	// visit as feedback; a second reschedule reaches the limit.
	r = decisionRun(w, `{}`)
	for round := 1; round <= 2; round++ {
		c := current(t, r, "classify")
		if c.Round != round || (round == 2) != (c.Inputs["previous_visit"] != nil) {
			t.Fatalf("round %d classify: %+v", round, c)
		}
		r.published(c, []byte(`{"next_step":"book"}`))
		r.published(current(t, r, "log"), []byte(`{}`))
		if _, ok := r.Current["ask_for_details"]; ok {
			t.Fatal("ran the other branch")
		}
		if got := r.skippedStages(); !reflect.DeepEqual(got, []string{"ask_for_details", "notify"}) {
			t.Fatalf("round %d skipped %v", round, got)
		}
		r.published(current(t, r, "schedule_visit"), []byte(`{"outcome":"reschedule","slots":[]}`))
	}
	if r.Status != "failed" || r.Round != 2 || r.Returns["confirm.reschedule"] != 1 {
		t.Fatalf("after the limit: %s round %d returns %v", r.Status, r.Round, r.Returns)
	}
	if got := stagesOf(r); !reflect.DeepEqual(got, []string{"classify", "log", "schedule_visit", "classify", "log", "schedule_visit"}) {
		t.Fatalf("visits %v", got)
	}
}

// A decision may send its own stage around again, a bounded number of times.
func TestWorkflowDecisionReturnToItselfIsBounded(t *testing.T) {
	w := visitWorkflow(t, "      unsure: {meaning: Not sure yet., return_to: classify, max_returns: 2, on_limit: needs_attention}\n")
	s := w.Stages["classify"]
	s.ReturnInputs = map[string]string{"earlier": "previous.classify.output"}
	w.Stages["classify"] = s
	if err := w.Validate([]fleet.Agent{coordinatorAgent}); err != nil {
		t.Fatal(err)
	}
	r := decisionRun(w, `{}`)
	for i := 0; i < 3; i++ {
		r.published(current(t, r, "classify"), []byte(`{"next_step":"unsure"}`))
	}
	if r.Status != "needs_attention" || len(r.Visits) != 3 || r.Returns["next_step.unsure"] != 2 {
		t.Fatalf("%s %v %v", r.Status, stagesOf(r), r.Returns)
	}
	if string(r.Visits[2].Inputs["earlier"]) != `{"next_step":"unsure"}` {
		t.Fatalf("feedback %s", r.Visits[2].Inputs)
	}
}

// A result read again, a reloaded journal and another scheduling pass start
// nothing more: each branch is launched once.
func TestWorkflowDecisionReplayStartsNothingTwice(t *testing.T) {
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	r := decisionRun(visitWorkflow(t, ""), `{}`)
	c := current(t, r, "classify")
	r.published(c, []byte(`{"next_step":"book"}`))
	r.published(c, []byte(`{"next_step":"clarify"}`))
	r.ready("", nil)
	if got := stagesOf(r); !reflect.DeepEqual(got, []string{"classify", "schedule_visit"}) || c.Decision != "book" {
		t.Fatalf("visits %v decision %s", got, c.Decision)
	}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	again, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	again.ready("", nil)
	if got := stagesOf(again); !reflect.DeepEqual(got, []string{"classify", "schedule_visit"}) {
		t.Fatalf("after reload: %v", got)
	}
	if !reflect.DeepEqual(again.Definition, r.Definition) || again.Definition.Stages["schedule_visit"].Prompt == "" || again.Definition.Decisions["next_step"].Cases["book"].Meaning == "" {
		t.Fatal("the frozen definition changed in the journal")
	}

	// The run's snapshot tells the GUI what was skipped and what still waits.
	var st snapshotStream
	if err := (&service{}).GetWorkflowRun(&fleetgrpc.GetWorkflowRunRequest{Fleet: "alpha", RunId: r.ID}, &st); err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Skipped []string            `json:"skipped"`
		Pending map[string][]string `json:"pending_inputs"`
		Def     struct {
			Decisions map[string]struct {
				From  string `json:"from"`
				Cases map[string]struct {
					To string `json:"to"`
				} `json:"cases"`
			} `json:"decisions"`
		} `json:"definition"`
	}
	if err := json.Unmarshal(st.buf, &snap); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snap.Skipped, []string{"ask_for_details"}) || len(snap.Pending) != 0 || snap.Def.Decisions["next_step"].Cases["book"].To != "schedule_visit" {
		t.Fatalf("snapshot %s", st.buf)
	}
	// Before the decision, a destination waits for it.
	fresh := decisionRun(visitWorkflow(t, ""), `{}`)
	fresh.ID = "aabbccddeeff00112233aacc"
	if err := fresh.save(); err != nil {
		t.Fatal(err)
	}
	st = snapshotStream{}
	if err := (&service{}).GetWorkflowRun(&fleetgrpc.GetWorkflowRunRequest{Fleet: "alpha", RunId: fresh.ID}, &st); err != nil {
		t.Fatal(err)
	}
	snap.Pending, snap.Skipped = nil, nil
	if err := json.Unmarshal(st.buf, &snap); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(snap.Pending["schedule_visit"], "decision next_step") || len(snap.Skipped) != 0 {
		t.Fatalf("waiting snapshot %s", st.buf)
	}
}

type snapshotStream struct {
	grpc.ServerStream
	buf []byte
}

func (s *snapshotStream) Send(r *fleetgrpc.GetWorkflowRunReply) error {
	s.buf = append(s.buf, r.GetRunJson()...)
	return nil
}

// A return hands back what ran in its round: the first review's return
// gives the plan that review only; the second's gives it both.
func TestWorkflowReturnHandsBackWhatRan(t *testing.T) {
	w, err := fleet.ParseWorkflow([]byte(`
name: review
entry_stage: plan
stages:
  plan:
    agent: worker
    inputs: {event: run.trigger_payload}
    return_inputs: {qa: previous.qa.output, qa2: previous.qa2.output}
  build:
    agent: worker
    inputs: {plan: stages.plan.output}
  qa:
    agent: worker
    inputs: {build: stages.build.output}
  qa2:
    agent: worker
    inputs: {qa: stages.qa.output}
decisions:
  next_step:
    from: qa
    field: next_step
    cases:
      issues: {return_to: plan, max_returns: 2, on_limit: needs_attention}
      pass: {to: qa2}
  next_step_2:
    from: qa2
    field: next_step
    cases:
      fail: {return_to: plan, max_returns: 2, on_limit: needs_attention}
      pass: {finish: succeeded}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate([]fleet.Agent{sharedWorker}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "aabbccddeeff00112233aabb", Fleet: "alpha", Workflow: w.Name, Status: "running", Started: time.Now().UTC(), Round: 1, Payload: json.RawMessage(`{}`), Definition: w, Agents: map[string]fleet.Agent{"worker": sharedWorker}, Current: map[string]int{}, Returns: map[string]int32{}}
	r.ready("", nil)
	feedback := func(round int, want ...string) {
		t.Helper()
		v := current(t, r, "plan")
		got := slices.Sorted(maps.Keys(v.Inputs))
		if r.Status != "running" || v.Round != round || !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d plan: run %s %s, round %d, inputs %v, want %v", round, r.Status, r.Failure, v.Round, got, want)
		}
	}
	r.published(current(t, r, "plan"), []byte(`{}`))
	r.published(current(t, r, "build"), []byte(`{}`))
	r.published(current(t, r, "qa"), []byte(`{"next_step":"issues","why":"tests fail"}`))
	feedback(2, "event", "qa")
	if got := string(current(t, r, "plan").Inputs["qa"]); got != `{"next_step":"issues","why":"tests fail"}` {
		t.Fatalf("qa's feedback %s", got)
	}
	r.published(current(t, r, "plan"), []byte(`{}`))
	r.published(current(t, r, "build"), []byte(`{}`))
	r.published(current(t, r, "qa"), []byte(`{"next_step":"pass"}`))
	r.published(current(t, r, "qa2"), []byte(`{"next_step":"fail","why":"slow"}`))
	feedback(3, "event", "qa", "qa2")
	if got := string(current(t, r, "plan").Inputs["qa2"]); got != `{"next_step":"fail","why":"slow"}` {
		t.Fatalf("qa2's feedback %s", got)
	}
}
