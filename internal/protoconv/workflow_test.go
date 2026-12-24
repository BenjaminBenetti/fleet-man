package protoconv

import (
	"reflect"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// Every field of a workflow, its stages' instructions, its decisions' cases
// and whether its stages share an instance crosses the wire and comes back the
// same.
func TestWorkflowWireRoundTrip(t *testing.T) {
	pinArity[fleet.Workflow](t, 8)
	pinArity[fleet.WorkflowStage](t, 9)
	pinArity[fleet.WorkflowNotify](t, 1)
	pinArity[fleet.WorkflowStart](t, 2)
	pinArity[fleet.WorkflowBack](t, 3)
	pinArity[fleet.WorkflowRoute](t, 4)
	pinArity[fleet.WorkflowDecision](t, 3)
	pinArity[fleet.WorkflowCase](t, 6)
	in := []fleet.Workflow{{
		Name: "Visit requests", EntryStage: "classify",
		Stages: map[string]fleet.WorkflowStage{
			"classify": {Agent: "coordinator", Prompt: "Decide.\nSay \"why\".", Inputs: map[string]string{"request": "run.trigger_payload"}, ReturnInputs: map[string]string{"before": "previous.classify.output"}},
			"book":     {Agent: "coordinator", Prompt: "Book it.", Inputs: map[string]string{"triage": "stages.classify.output"}, Back: &fleet.WorkflowBack{To: "classify", MaxReturns: 3, OnLimit: "continue"}},
			"legacy":   {Agent: "a", Inputs: map[string]string{"x": "stages.book.output"}, SwitchOn: "output.decision", Routes: map[string]fleet.WorkflowRoute{"r": {ReturnTo: "classify", MaxReturns: 2, OnLimit: "failed"}}},
			"tell":     {Inputs: map[string]string{"triage": "stages.classify.output"}, Notify: &fleet.WorkflowNotify{Message: "Look at {{triage.why}}"}},
			"ping":     {Inputs: map[string]string{"triage": "stages.classify.output"}, Notify: &fleet.WorkflowNotify{}},
			"go":       {Inputs: map[string]string{"triage": "stages.classify.output"}, Start: &fleet.WorkflowStart{Workflow: "plain", Wait: true}},
		},
		Decisions: map[string]fleet.WorkflowDecision{"next_step": {From: "classify", Field: "triage.next", Cases: map[string]fleet.WorkflowCase{
			"book":  {Meaning: "ready", To: "book"},
			"stop":  {Finish: "needs_attention"},
			"again": {Meaning: "unsure", ReturnTo: "classify", MaxReturns: 3, OnLimit: "failed"},
			"ask":   {Meaning: "needs a person", To: "tell"},
		}}},
	}, {Name: "plain", EntryStage: "a", Stages: map[string]fleet.WorkflowStage{"a": {Agent: "x", Inputs: map[string]string{"e": "run.trigger_payload"}}}}, {
		Name: "apart", EntryStage: "a", InstancePerStage: true, MemoryLimitGB: 12.5, StageTimeoutMinutes: 150, Returns: map[string]string{"a": "stages.a.output"}, Stages: map[string]fleet.WorkflowStage{"a": {Agent: "x", Inputs: map[string]string{"e": "run.trigger_payload"}}},
	}}
	out := WorkflowsFromProto(WorkflowsToProto(in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip:\n%+v\n%+v", in, out)
	}
	if p := WorkflowsToProto(in[1:])[0]; p.GetDecisions() != nil || p.GetStages()["a"].GetPrompt() != "" || p.GetInstancePerStage() || p.GetMemoryLimitGb() != 0 || p.GetStageTimeoutMinutes() != 0 || p.GetStages()["a"].GetNotify() != nil || p.GetStages()["a"].GetBack() != nil || p.GetStages()["a"].GetStart() != nil {
		t.Fatalf("a plain workflow gained fields: %v", p)
	}
}
