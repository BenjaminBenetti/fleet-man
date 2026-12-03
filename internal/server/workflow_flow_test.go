package server

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

func inputsOf(v *workflowVisit) []string { return slices.Sorted(maps.Keys(v.Inputs)) }

// validRun is a run of w, which must be valid, by the coordinator.
func validRun(t *testing.T, w fleet.Workflow) *workflowRun {
	t.Helper()
	if err := w.Validate([]fleet.Agent{coordinatorAgent}); err != nil {
		t.Fatal(err)
	}
	return decisionRun(w, `{"message":"hello"}`)
}

// A stage after both branches of a decision runs after the one taken, with
// its result; the other branch's is left out.
func TestWorkflowMergeAfterBranches(t *testing.T) {
	for _, tc := range []struct{ choice, branch, input string }{
		{"book", "schedule_visit", "visit"},
		{"clarify", "ask_for_details", "details"},
	} {
		t.Run(tc.choice, func(t *testing.T) {
			w := visitWorkflow(t, "").Clone()
			w.Stages["reply"] = fleet.WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output", "details": "stages.ask_for_details.output"}}
			r := validRun(t, w)
			r.published(current(t, r, "classify"), []byte(`{"next_step":"`+tc.choice+`"}`))
			if _, ok := r.Current["reply"]; ok {
				t.Fatal("reply started before its branch was done")
			}
			r.published(current(t, r, tc.branch), []byte(`{"text":"hi"}`))
			reply := current(t, r, "reply")
			if got := inputsOf(reply); !reflect.DeepEqual(got, []string{tc.input}) || string(reply.Inputs[tc.input]) != `{"text":"hi"}` {
				t.Fatalf("reply's inputs %v", reply.Inputs)
			}
			r.published(reply, []byte(`{}`))
			if r.Status != "succeeded" {
				t.Fatalf("run %s %s", r.Status, r.Failure)
			}
		})
	}
	// A stage that reads only the branch not taken is skipped, as before,
	// the trigger payload it reads too or not.
	w := visitWorkflow(t, "").Clone()
	w.Stages["confirm"] = fleet.WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output"}}
	w.Stages["thank"] = fleet.WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output", "event": "run.trigger_payload"}}
	r := validRun(t, w)
	r.published(current(t, r, "classify"), []byte(`{"next_step":"clarify"}`))
	r.published(current(t, r, "ask_for_details"), []byte(`{}`))
	if r.Status != "succeeded" || !slices.Contains(r.skippedStages(), "confirm") || !slices.Contains(r.skippedStages(), "thank") {
		t.Fatalf("run %s %s, skipped %v", r.Status, r.Failure, r.skippedStages())
	}
}

// Two decisions may lead to one stage: it runs when either chooses it.
func TestWorkflowTwoDecisionsToOneStage(t *testing.T) {
	w := visitWorkflow(t, "").Clone()
	w.Decisions["then"] = fleet.WorkflowDecision{From: "schedule_visit", Field: "next", Cases: map[string]fleet.WorkflowCase{
		"more": {To: "ask_for_details"},
		"done": {Finish: "succeeded"},
	}}
	// Straight there by the first decision: the second one's stage is skipped,
	// so nothing waits for it.
	r := validRun(t, w)
	r.published(current(t, r, "classify"), []byte(`{"next_step":"clarify"}`))
	ask := current(t, r, "ask_for_details")
	r.published(ask, []byte(`{}`))
	if r.Status != "succeeded" {
		t.Fatalf("by the first decision: run %s %s", r.Status, r.Failure)
	}
	// There by the second one, after booking.
	r = validRun(t, w)
	r.published(current(t, r, "classify"), []byte(`{"next_step":"book"}`))
	if _, ok := r.Current["ask_for_details"]; ok {
		t.Fatal("ask_for_details started though no decision chose it yet")
	}
	r.published(current(t, r, "schedule_visit"), []byte(`{"next":"more"}`))
	r.published(current(t, r, "ask_for_details"), []byte(`{}`))
	if r.Status != "succeeded" {
		t.Fatalf("by the second decision: run %s %s", r.Status, r.Failure)
	}
	// Neither chooses it.
	r = validRun(t, w)
	r.published(current(t, r, "classify"), []byte(`{"next_step":"book"}`))
	r.published(current(t, r, "schedule_visit"), []byte(`{"next":"done"}`))
	if r.Status != "succeeded" || !slices.Contains(r.skippedStages(), "ask_for_details") {
		t.Fatalf("by neither: run %s %s, skipped %v", r.Status, r.Failure, r.skippedStages())
	}
}

// loopWorkflow: plan, build, then QA, whose decision sends issues to a fixer
// that always goes back to the plan, with its result as feedback.
func loopWorkflow(t *testing.T, onLimit string) fleet.Workflow {
	t.Helper()
	w, err := fleet.ParseWorkflow([]byte(`
name: loop
entry_stage: plan
stages:
  plan:
    agent: coordinator
    inputs: {event: run.trigger_payload}
    return_inputs: {fix: previous.fix.output}
  build:
    agent: coordinator
    inputs: {plan: stages.plan.output}
  qa:
    agent: coordinator
    inputs: {build: stages.build.output}
  fix:
    agent: coordinator
    inputs: {qa: stages.qa.output}
    back: {to: plan, max_returns: 2, on_limit: ` + onLimit + `}
decisions:
  verdict:
    from: qa
    field: next_step
    cases:
      issues: {to: fix}
      pass: {finish: succeeded}
`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func round(t *testing.T, r *workflowRun, verdict string) {
	t.Helper()
	r.published(current(t, r, "plan"), []byte(`{}`))
	r.published(current(t, r, "build"), []byte(`{}`))
	r.published(current(t, r, "qa"), []byte(`{"next_step":"`+verdict+`"}`))
}

// A stage on a branch goes back every time it runs: the decision ends the loop
// by choosing the other case, or the limit does.
func TestWorkflowWayBackFromABranch(t *testing.T) {
	r := validRun(t, loopWorkflow(t, "needs_attention"))
	round(t, r, "issues")
	r.published(current(t, r, "fix"), []byte(`{"patch":"x"}`))
	plan := current(t, r, "plan")
	if r.Status != "running" || r.Round != 2 || plan.Round != 2 || !reflect.DeepEqual(inputsOf(plan), []string{"event", "fix"}) || string(plan.Inputs["fix"]) != `{"patch":"x"}` {
		t.Fatalf("after the fix: run %s %s round %d; plan %+v", r.Status, r.Failure, r.Round, plan)
	}
	if _, ok := r.Current["fix"]; ok {
		t.Fatal("the fix of the last round is still current")
	}
	round(t, r, "pass")
	if r.Status != "succeeded" {
		t.Fatalf("after a pass: run %s %s", r.Status, r.Failure)
	}

	r = validRun(t, loopWorkflow(t, "needs_attention"))
	for range 2 {
		round(t, r, "issues")
		r.published(current(t, r, "fix"), []byte(`{}`))
	}
	round(t, r, "issues")
	r.published(current(t, r, "fix"), []byte(`{}`))
	if r.Status != "needs_attention" || r.Round != 3 {
		t.Fatalf("past the limit: run %s round %d", r.Status, r.Round)
	}
}

// A plain loop, with no decision: the critic always sends the draft back, and
// once it did as often as it may, the run goes on to what reads its result.
func TestWorkflowWayBackThenContinue(t *testing.T) {
	w, err := fleet.ParseWorkflow([]byte(`
name: refine
entry_stage: write
stages:
  write:
    agent: coordinator
    inputs: {event: run.trigger_payload}
    return_inputs: {critique: previous.critic.output}
  critic:
    agent: coordinator
    inputs: {draft: stages.write.output}
    back: {to: write, max_returns: 2, on_limit: continue}
  publish:
    agent: coordinator
    inputs: {review: stages.critic.output, draft: stages.write.output}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := validRun(t, w)
	var rounds []int
	for range 3 {
		v := current(t, r, "write")
		rounds = append(rounds, v.Round)
		r.published(v, []byte(`{"draft":"d"}`))
		if _, ok := r.Current["publish"]; ok {
			t.Fatalf("publish started in round %d", r.Round)
		}
		r.published(current(t, r, "critic"), []byte(`{"notes":"n"}`))
	}
	if !reflect.DeepEqual(rounds, []int{1, 2, 3}) {
		t.Fatalf("write's rounds %v", rounds)
	}
	if got := inputsOf(current(t, r, "write")); !reflect.DeepEqual(got, []string{"critique", "event"}) {
		t.Fatalf("write's last inputs %v", got)
	}
	r.published(current(t, r, "publish"), []byte(`{}`))
	if r.Status != "succeeded" || r.Returns["critic.back"] != 2 {
		t.Fatalf("run %s %s, returns %v", r.Status, r.Failure, r.Returns)
	}
}

// A stage that goes back to itself runs again, and past the limit ends the run.
func TestWorkflowWayBackToItself(t *testing.T) {
	w, err := fleet.ParseWorkflow([]byte(`
name: poll
entry_stage: poll
stages:
  poll:
    agent: coordinator
    inputs: {event: run.trigger_payload}
    return_inputs: {last: previous.poll.output}
    back: {to: poll, max_returns: 2, on_limit: failed}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := validRun(t, w)
	for i := range 3 {
		v := current(t, r, "poll")
		if v.Round != i+1 || (i > 0) != (string(v.Inputs["last"]) == `{"n":1}`) {
			t.Fatalf("visit %d: round %d, inputs %v", i, v.Round, v.Inputs)
		}
		r.published(v, []byte(`{"n":1}`))
	}
	if r.Status != "failed" {
		t.Fatalf("run %s", r.Status)
	}
}
