package fleet

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// startFlow is a workflow whose decision may start the workflow target, with
// the plan for its input.
func startFlow(name, target string) Workflow {
	return Workflow{Name: name, EntryStage: "plan",
		Stages: map[string]WorkflowStage{
			"plan":  {Agent: "worker", Inputs: map[string]string{"event": "run.trigger_payload"}},
			"start": {Inputs: map[string]string{"plan": "stages.plan.output"}, Start: &WorkflowStart{Workflow: target}},
		},
		Decisions: map[string]WorkflowDecision{"verdict": {From: "plan", Field: "verdict", Cases: map[string]WorkflowCase{"approved": {To: "start"}, "rejected": {Finish: "needs_attention"}}}},
	}
}

func plainFlow(name string) Workflow {
	return Workflow{Name: name, EntryStage: "only", Stages: map[string]WorkflowStage{"only": {Agent: "worker", Inputs: map[string]string{"event": "run.trigger_payload"}}}}
}

func startFleet(workflows ...Workflow) FleetSettings {
	return FleetSettings{Agents: []Agent{{Name: "worker", Command: "true", Backend: BackendDevcontainer}}, Workflows: workflows}
}

func TestStartStageValidation(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	if err := startFlow("w", "implement").Validate(agents); err != nil {
		t.Fatalf("a start stage: %v", err)
	}
	// A decision's case runs it with no input of its own.
	w := startFlow("w", "implement")
	w.Stages["start"] = WorkflowStage{Start: &WorkflowStart{Workflow: "implement"}}
	if err := w.Validate(agents); err != nil {
		t.Fatalf("a case's start stage: %v", err)
	}
	// It may start the workflow, and a later stage may read its result.
	w = Workflow{Name: "w", EntryStage: "start", Stages: map[string]WorkflowStage{
		"start": {Inputs: map[string]string{"event": "run.trigger_payload"}, Start: &WorkflowStart{Workflow: "implement"}},
		"tell":  {Inputs: map[string]string{"started": "stages.start.output"}, Notify: &WorkflowNotify{Message: "{{started.run_id}}"}},
	}}
	if err := w.Validate(agents); err != nil {
		t.Fatalf("an entry start stage: %v", err)
	}
	stage := func(change func(s *WorkflowStage)) func(w *Workflow) {
		return func(w *Workflow) { s := w.Stages["start"]; change(&s); w.Stages["start"] = s }
	}
	for name, tc := range map[string]struct {
		change func(w *Workflow)
		want   string
	}{
		"with an agent":     {stage(func(s *WorkflowStage) { s.Agent = "worker" }), "has no agent"},
		"with instructions": {stage(func(s *WorkflowStage) { s.Prompt = "do" }), "has no instructions"},
		"with feedback":     {stage(func(s *WorkflowStage) { s.ReturnInputs = map[string]string{"x": "previous.plan.output"} }), "takes no return_inputs"},
		"with switch_on":    {stage(func(s *WorkflowStage) { s.SwitchOn = "output.run_id" }), "routes nothing"},
		"with routes":       {stage(func(s *WorkflowStage) { s.Routes = map[string]WorkflowRoute{"x": {Finish: "failed"}} }), "routes nothing"},
		"with a way back":   {stage(func(s *WorkflowStage) { s.Back = &WorkflowBack{To: "plan", MaxReturns: 1, OnLimit: "failed"} }), "no way back"},
		"that notifies":     {stage(func(s *WorkflowStage) { s.Notify = &WorkflowNotify{} }), "cannot notify"},
		"with no workflow":  {stage(func(s *WorkflowStage) { s.Start = &WorkflowStart{} }), "names no workflow"},
		"with a blank one":  {stage(func(s *WorkflowStage) { s.Start = &WorkflowStart{Workflow: "  "} }), "names no workflow"},
		"decided on": {func(w *Workflow) {
			w.Stages["next"] = WorkflowStage{Agent: "worker"}
			w.Decisions["d"] = WorkflowDecision{From: "start", Field: "run_id", Cases: map[string]WorkflowCase{"a": {To: "next"}}}
		}, "a start stage"},
		"connected to nothing": {func(w *Workflow) {
			w.Decisions = nil
			w.Stages["start"] = WorkflowStage{Start: &WorkflowStart{Workflow: "implement"}}
		}, "has no inputs"},
	} {
		w := startFlow("w", "implement")
		tc.change(&w)
		if err := w.Validate(agents); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "start") {
			t.Errorf("a start stage %s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestAgentlessStages(t *testing.T) {
	for _, tc := range []struct {
		stage WorkflowStage
		want  bool
	}{
		{WorkflowStage{Agent: "worker"}, false},
		{WorkflowStage{Notify: &WorkflowNotify{}}, true},
		{WorkflowStage{Start: &WorkflowStart{Workflow: "w"}}, true},
	} {
		if got := tc.stage.Agentless(); got != tc.want {
			t.Errorf("%+v: agentless %v, want %v", tc.stage, got, tc.want)
		}
	}
	if got := startFlow("w", "implement").UsedAgents(); !slices.Equal(got, []string{"worker"}) {
		t.Errorf("used agents %q, want only the agent stage's", got)
	}
}

func TestValidateStarts(t *testing.T) {
	w := startFlow("plan", "implement")
	if err := w.ValidateStarts([]Workflow{plainFlow("other"), plainFlow("implement")}); err != nil {
		t.Errorf("a workflow that is there: %v", err)
	}
	if err := w.ValidateStarts([]Workflow{plainFlow("other")}); err == nil || !strings.Contains(err.Error(), "stage start") || !strings.Contains(err.Error(), `"implement"`) {
		t.Errorf("a missing workflow: %v, want the stage and the workflow named", err)
	}
	if err := startFlow("plan", "plan").ValidateStarts(nil); err != nil {
		t.Errorf("itself: %v", err)
	}
	if err := plainFlow("plain").ValidateStarts(nil); err != nil {
		t.Errorf("a workflow that starts none: %v", err)
	}
}

func TestUpsertWorkflowChecksWhatItStarts(t *testing.T) {
	s := startFleet(plainFlow("other"))
	if got, err := UpsertWorkflow(s, startFlow("plan", "implement")); err == nil || !strings.Contains(err.Error(), `"implement"`) || len(got.Workflows) != 1 {
		t.Errorf("a missing workflow: %v, %d workflows", err, len(got.Workflows))
	}
	if _, err := UpsertWorkflow(s, startFlow("plan", "other")); err != nil {
		t.Errorf("a workflow that is there: %v", err)
	}
	if _, err := UpsertWorkflow(s, startFlow("plan", "plan")); err != nil {
		t.Errorf("a new workflow that starts itself: %v", err)
	}
}

func TestDeleteWorkflowThatAnotherStarts(t *testing.T) {
	s := startFleet(startFlow("plan", "implement"), plainFlow("implement"), startFlow("loop", "loop"))
	if got, err := DeleteWorkflow(s, "implement"); err == nil || !strings.Contains(err.Error(), `workflow "plan"`) || len(got.Workflows) != 3 {
		t.Errorf("deleted a workflow another one starts: %v", err)
	}
	if got, err := DeleteWorkflow(s, "loop"); err != nil || len(got.Workflows) != 2 {
		t.Errorf("a workflow only it starts: %v", err)
	}
	s, err := DeleteWorkflow(s, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteWorkflow(s, "implement"); err != nil {
		t.Errorf("a workflow none starts any more: %v", err)
	}
}

func TestStartStageCloneAndYAML(t *testing.T) {
	w := startFlow("plan", "implement")
	w.Clone().Stages["start"].Start.Workflow = "changed"
	if w.Stages["start"].Start.Workflow != "implement" {
		t.Fatal("Clone shares what a stage starts")
	}
	b, err := yaml.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseWorkflow(b)
	if err != nil || !reflect.DeepEqual(back.Stages["start"], w.Stages["start"]) || strings.Contains(string(b), `agent: ""`) {
		t.Fatalf("YAML %s: %v %+v", b, err, back.Stages["start"])
	}
	back, err = ParseWorkflow([]byte("name: w\nentry_stage: go\nstages:\n  go:\n    start: {workflow: implement}\n    inputs: {event: run.trigger_payload}\n"))
	if err != nil || back.Stages["go"].Start == nil || back.Stages["go"].Start.Workflow != "implement" {
		t.Fatalf("as documented: %v %+v", err, back.Stages["go"])
	}
}

func waiting(w Workflow) Workflow {
	w = w.Clone()
	for _, st := range w.Stages {
		if st.Start != nil {
			st.Start.Wait = true
		}
	}
	return w
}

// Only a start stage that waits has a result to decide on.
func TestDecisionOnAStartStage(t *testing.T) {
	w := startFlow("plan", "implement")
	w.Decisions["ended"] = WorkflowDecision{From: "start", Field: "status", Cases: map[string]WorkflowCase{"succeeded": {Finish: "succeeded"}, "failed": {ReturnTo: "plan", MaxReturns: 1, OnLimit: "failed"}}}
	agents := []Agent{{Name: "worker"}}
	if err := w.Validate(agents); err == nil || !strings.Contains(err.Error(), "does not wait") {
		t.Errorf("without waiting: %v", err)
	}
	if err := waiting(w).Validate(agents); err != nil {
		t.Errorf("with waiting: %v", err)
	}
}

// Workflows may start each other in a cycle, but not wait for each other in one.
func TestWaitLoop(t *testing.T) {
	a, b, c := startFlow("a", "b"), startFlow("b", "c"), startFlow("c", "a")
	for name, tc := range map[string]struct {
		w      Workflow
		others []Workflow
		want   string
	}{
		"itself":              {waiting(startFlow("a", "a")), nil, "a → a"},
		"through others":      {waiting(a), []Workflow{waiting(b), waiting(c)}, "a → b → c → a"},
		"one does not wait":   {waiting(a), []Workflow{b, waiting(c)}, ""},
		"the saved one did":   {a, []Workflow{waiting(a), waiting(b), waiting(c)}, ""},
		"another loop's past": {waiting(startFlow("x", "a")), []Workflow{waiting(a), waiting(b), waiting(c)}, ""},
		"no loop":             {waiting(a), []Workflow{waiting(b), plainFlow("c")}, ""},
	} {
		err := tc.w.ValidateStarts(append(tc.others, plainFlow("d")))
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), "("+tc.want+")") {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestWorkflowReturns(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	w := waiting(startFlow("plan", "implement"))
	w.Returns = map[string]string{"plan": "stages.plan.output", "event": "run.trigger_payload"}
	if err := w.Validate(agents); err != nil {
		t.Fatal(err)
	}
	b, err := yaml.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseWorkflow(b)
	if err != nil || !reflect.DeepEqual(back.Returns, w.Returns) || !back.Stages["start"].Start.Wait {
		t.Fatalf("YAML %s: %v %+v", b, err, back)
	}
	if got := w.WithoutStage("plan").Returns; !reflect.DeepEqual(got, map[string]string{"event": "run.trigger_payload"}) || len(w.Returns) != 2 {
		t.Errorf("without the stage it returns: %v, of %v", got, w.Returns)
	}
	for ref, name := range map[string]string{"stages.gone.output": "x", "previous.plan.output": "y", "run.trigger_payload": " "} {
		w.Returns = map[string]string{name: ref}
		if err := w.Validate(agents); err == nil || !strings.Contains(err.Error(), "returns") {
			t.Errorf("%q: %q: %v", name, ref, err)
		}
	}
}
