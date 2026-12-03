package fleet

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func visitRequests(t *testing.T) Workflow {
	t.Helper()
	data, err := os.ReadFile("../../plan/examples/visit-requests.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w, err := ParseWorkflow(data)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

var coordinator = []Agent{{Name: "coordinator", SystemPrompt: "You coordinate home visits."}}

// Old and new definitions survive YAML, as `fleet workflow show` writes it and
// `apply` reads it, without losing a prompt, a case or a meaning.
func TestWorkflowYAMLRoundTripKeepsDecisionsAndPrompts(t *testing.T) {
	for _, file := range []string{"visit-requests.yaml", "review-brief.yaml", "canonical-digest.yaml", "invoice-settlement.yaml"} {
		data, err := os.ReadFile("../../plan/examples/" + file)
		if err != nil {
			t.Fatal(err)
		}
		w, err := ParseWorkflow(data)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		var buf bytes.Buffer
		if err := yaml.NewEncoder(&buf).Encode(w); err != nil {
			t.Fatal(err)
		}
		again, err := ParseWorkflow(buf.Bytes())
		if err != nil {
			t.Fatalf("%s: reparse: %v\n%s", file, err, buf.String())
		}
		if !reflect.DeepEqual(w, again) {
			t.Errorf("%s changed in a round trip:\n%s", file, buf.String())
		}
		if file == "review-brief.yaml" && (len(w.Decisions) != 0 || strings.Contains(buf.String(), "decisions") || strings.Contains(buf.String(), "prompt")) {
			t.Errorf("a legacy definition gained new keys:\n%s", buf.String())
		}
	}
	w := visitRequests(t)
	if err := w.Validate(coordinator); err != nil {
		t.Fatal(err)
	}
	if w.Stages["classify"].Prompt == w.Stages["schedule_visit"].Prompt || !strings.Contains(w.Stages["classify"].Prompt, "\nBook it only") {
		t.Errorf("stage prompts: %q", w.Stages["classify"].Prompt)
	}
	d := w.Decisions["next_step"]
	if d.From != "classify" || d.Field != "next_step" || d.Cases["book"].To != "schedule_visit" || d.Cases["archive"].Finish != "succeeded" || d.Cases["clarify"].Meaning == "" {
		t.Errorf("decision: %+v", d)
	}
	// Quotes and newlines in a prompt and a meaning stay as they are.
	w.Stages["classify"] = WorkflowStage{Agent: "coordinator", Prompt: "Say \"hi\" and 'bye'\n  $(not run) `nor this`\n", Inputs: w.Stages["classify"].Inputs}
	c := d.Cases["book"]
	c.Meaning = "it's \"ready\"\nreally"
	d.Cases["book"] = c
	var buf bytes.Buffer
	if err := yaml.NewEncoder(&buf).Encode(w); err != nil {
		t.Fatal(err)
	}
	again, err := ParseWorkflow(buf.Bytes())
	if err != nil || !reflect.DeepEqual(w, again) {
		t.Fatalf("quoted text changed: %v\n%s", err, buf.String())
	}
}

func TestWorkflowDecisionValidation(t *testing.T) {
	agents := coordinator
	if err := visitRequests(t).Validate(agents); err != nil {
		t.Fatal(err)
	}
	type change func(w *Workflow)
	setCase := func(value string, c WorkflowCase) change {
		return func(w *Workflow) { w.Decisions["next_step"].Cases[value] = c }
	}
	back := func(id string, b WorkflowBack) change {
		return func(w *Workflow) {
			s := w.Stages[id]
			s.Back = &b
			w.Stages[id] = s
		}
	}
	for _, tc := range []struct {
		name, want string
		change     change
	}{
		{"decision id of a stage", "has the id of a stage", func(w *Workflow) {
			w.Decisions["classify"] = w.Decisions["next_step"]
			delete(w.Decisions, "next_step")
		}},
		{"invalid decision id", "invalid decision id", func(w *Workflow) {
			w.Decisions["next step"] = w.Decisions["next_step"]
			delete(w.Decisions, "next_step")
		}},
		{"unknown deciding stage", "unknown stage \"nobody\" to decide on", func(w *Workflow) { d := w.Decisions["next_step"]; d.From = "nobody"; w.Decisions["next_step"] = d }},
		{"dangling destination", "unknown stage \"gone\"", setCase("book", WorkflowCase{To: "gone"})},
		{"destination before the decision", "runs before classify decides", setCase("book", WorkflowCase{To: "classify"})},
		{"no action", "choose one thing it does", setCase("book", WorkflowCase{Meaning: "nothing"})},
		{"two actions", "choose one thing it does", setCase("book", WorkflowCase{To: "schedule_visit", Finish: "succeeded"})},
		{"limit on a finish", "belong to a return", setCase("archive", WorkflowCase{Finish: "succeeded", MaxReturns: 2})},
		{"unknown outcome", "unknown outcome", setCase("archive", WorkflowCase{Finish: "done"})},
		{"return elsewhere", "not classify or a stage before it", setCase("archive", WorkflowCase{ReturnTo: "schedule_visit", MaxReturns: 1, OnLimit: "failed"})},
		{"unbounded return", "positive max_returns", setCase("archive", WorkflowCase{ReturnTo: "classify", OnLimit: "failed"})},
		{"return without outcome", "positive max_returns", setCase("archive", WorkflowCase{ReturnTo: "classify", MaxReturns: 1})},
		{"empty case", "must be nonblank", setCase("", WorkflowCase{Finish: "failed"})},
		{"untrimmed case", "must be nonblank", setCase(" book", WorkflowCase{Finish: "failed"})},
		{"control character", "printable", setCase("bo\nok", WorkflowCase{Finish: "failed"})},
		{"long case", "longer than", setCase(strings.Repeat("x", MaxCaseValueLen+1), WorkflowCase{Finish: "failed"})},
		{"long meaning", "meaning is", setCase("book", WorkflowCase{To: "schedule_visit", Meaning: strings.Repeat("m", MaxCaseMeaningLen+1)})},
		{"bad field", "must name a field", func(w *Workflow) { d := w.Decisions["next_step"]; d.Field = "output..x"; w.Decisions["next_step"] = d }},
		{"no cases", "at least one case", func(w *Workflow) { d := w.Decisions["next_step"]; d.Cases = nil; w.Decisions["next_step"] = d }},
		{"two decisions on one stage", "both decide on classify", func(w *Workflow) {
			w.Decisions["again"] = WorkflowDecision{From: "classify", Field: "other", Cases: map[string]WorkflowCase{"x": {Finish: "failed"}}}
		}},
		{"routes and a decision", "move its routes", func(w *Workflow) {
			s := w.Stages["classify"]
			s.SwitchOn, s.Routes = "output.x", map[string]WorkflowRoute{"y": {Finish: "failed"}}
			w.Stages["classify"] = s
		}},
		{"way back to a later stage", `stage ask_for_details goes back to "schedule_visit", which is not ask_for_details or a stage before it`, back("ask_for_details", WorkflowBack{To: "schedule_visit", MaxReturns: 1, OnLimit: "failed"})},
		{"way back to no stage", `goes back to "gone"`, back("ask_for_details", WorkflowBack{To: "gone", MaxReturns: 1, OnLimit: "failed"})},
		{"way back without a limit", "needs a positive max_returns", back("ask_for_details", WorkflowBack{To: "classify", OnLimit: "failed"})},
		{"way back with no outcome", "an outcome or continue for on_limit", back("ask_for_details", WorkflowBack{To: "classify", MaxReturns: 2, OnLimit: "later"})},
		{"way back from a decided stage", "so decision next_step on its result would never be read", back("classify", WorkflowBack{To: "classify", MaxReturns: 2, OnLimit: "failed"})},
		{"way back and routes", "so its routes would never be read", func(w *Workflow) {
			s := w.Stages["ask_for_details"]
			s.SwitchOn, s.Routes = "output.x", map[string]WorkflowRoute{"y": {Finish: "failed"}}
			s.Back = &WorkflowBack{To: "classify", MaxReturns: 1, OnLimit: "failed"}
			w.Stages["ask_for_details"] = s
		}},
		{"cycle through a decision", "cycle between stages", func(w *Workflow) {
			s := w.Stages["classify"]
			w.EntryStage = "intake"
			w.Stages["intake"] = WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"event": PayloadRef}}
			s.Inputs = map[string]string{"request": "stages.intake.output", "later": "stages.schedule_visit.output"}
			w.Stages["classify"] = s
		}},
		{"long instructions", "instructions are", func(w *Workflow) {
			s := w.Stages["classify"]
			s.Prompt = strings.Repeat("p", MaxStagePromptLen+1)
			w.Stages["classify"] = s
		}},
		{"stray return inputs", "without a return route", func(w *Workflow) {
			s := w.Stages["classify"]
			s.ReturnInputs = map[string]string{"before": "previous.classify.output"}
			w.Stages["classify"] = s
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := visitRequests(t).Clone()
			tc.change(&w)
			err := w.Validate(agents)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
	// Any printable value is a case: nothing about approval or rejection.
	w := visitRequests(t).Clone()
	w.Decisions["next_step"].Cases["Rückruf B-2 ✓"] = WorkflowCase{Meaning: "call back", Finish: "needs_attention"}
	w.Decisions["next_step"].Cases["again"] = WorkflowCase{ReturnTo: "classify", MaxReturns: 2, OnLimit: "failed"}
	s := w.Stages["classify"]
	s.ReturnInputs = map[string]string{"before": "previous.classify.output"}
	w.Stages["classify"] = s
	// A stage after the chosen branch may also read the deciding stage.
	w.Stages["confirm"] = WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output", "triage": "stages.classify.output"}}
	// A stage a decision leads to may read nothing else.
	w.Stages["notice"] = WorkflowStage{Agent: "coordinator", Prompt: "Send the archive notice."}
	w.Decisions["next_step"].Cases["notify"] = WorkflowCase{To: "notice"}
	if err := w.Validate(agents); err != nil {
		t.Fatal(err)
	}
	if !w.Ancestors("notice")["classify"] || !w.Ancestors("confirm")["classify"] {
		t.Error("a decision's destination does not depend on the deciding stage")
	}
}

// PayloadRef keeps the test's definitions short.
const PayloadRef = "run.trigger_payload"

func TestWorkflowBriefTellsTheDecidingStageOnly(t *testing.T) {
	w := visitRequests(t).Clone()
	w.Decisions["next_step"].Cases["recheck"] = WorkflowCase{Meaning: "Unsure; look again.", ReturnTo: "classify", MaxReturns: 2, OnLimit: "needs_attention"}
	b := w.Brief("classify")
	if b.Decision == nil || b.Decision.ID != "next_step" || len(b.Decision.Cases) != 4 {
		t.Fatalf("brief %+v", b)
	}
	text := b.Text()
	for _, want := range []string{
		"Instructions for this stage:\nRead the visitor's request",
		`Set the string field "next_step" of your JSON object to exactly one of these values:`,
		"- \"book\": The request has an address and a date range we can work with.\n  If you choose it, Fleet runs stage schedule_visit next.",
		"- \"clarify\": The visitor wants a visit, but the address or the dates are missing.\n  If you choose it, Fleet runs stage ask_for_details next.",
		"- \"archive\": Spam, an unsubscribe, or nothing we need to act on.\n  If you choose it, the run ends as succeeded.",
		"- \"recheck\": Unsure; look again.\n  If you choose it, Fleet runs this stage again, at most 2 times in this run; after that the run ends as needs attention.",
		"the stages of the other values do not run. A missing field or any other value fails the run.",
		`{"next_step":"archive"}`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("brief lacks %q:\n%s", want, text)
		}
	}
	other := w.Brief("schedule_visit")
	if other.Decision != nil || strings.Contains(other.Text(), "classify") || strings.Contains(other.Text(), "Read the visitor") || !strings.HasPrefix(other.Text(), "Instructions for this stage:\nPropose two visit slots") {
		t.Errorf("a branch's brief: %q", other.Text())
	}
	if text := (Workflow{Stages: map[string]WorkflowStage{"a": {Agent: "x"}}}).Brief("a").Text(); text != "" {
		t.Errorf("a plain stage's brief: %q", text)
	}
	// A nested field gets a nested example.
	d := w.Decisions["next_step"]
	d.Field = "triage.next_step"
	w.Decisions["next_step"] = d
	if text := w.Brief("classify").Text(); !strings.Contains(text, `{"triage":{"next_step":"archive"}}`) {
		t.Errorf("nested example: %s", text)
	}
}

func TestWorkflowBriefOfLegacyRoutes(t *testing.T) {
	data, err := os.ReadFile("../../plan/examples/review-brief.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w, err := ParseWorkflow(data)
	if err != nil {
		t.Fatal(err)
	}
	text := w.Brief("combine").Text()
	for _, want := range []string{`Set the string field "decision"`, "- \"approve\"\n  If you choose it, the run ends as succeeded.", "- \"reject\"\n  If you choose it, Fleet sends the run back to stage summarize for another round, at most 2 times in this run; after that the run ends as needs attention."} {
		if !strings.Contains(text, want) {
			t.Errorf("legacy brief lacks %q:\n%s", want, text)
		}
	}
	if w.Brief("summarize").Text() != "" {
		t.Error("a legacy stage without a switch got a brief")
	}
}

func TestDecisionValue(t *testing.T) {
	for _, tc := range []struct{ result, field, want, err string }{
		{`{"next_step":"book"}`, "next_step", "book", ""},
		{`{"triage":{"next_step":"clarify"}}`, "triage.next_step", "clarify", ""},
		{`{"next_step":""}`, "next_step", "", ""},
		{`{}`, "next_step", "", "no field"},
		{`{"next_step":3}`, "next_step", "", "not a string"},
		{`{"next_step":null}`, "next_step", "", "not a string"},
		{`{"triage":"x"}`, "triage.next_step", "", "no field"},
	} {
		got, err := DecisionValue([]byte(tc.result), tc.field)
		if got != tc.want || (tc.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s %s: %q %v", tc.result, tc.field, got, err)
		}
	}
}

func TestWithoutStageDropsItsDecisionAndCases(t *testing.T) {
	w := visitRequests(t)
	n := w.WithoutStage("ask_for_details")
	if _, ok := n.Decisions["next_step"].Cases["clarify"]; ok || len(n.Decisions["next_step"].Cases) != 2 {
		t.Errorf("cases left: %+v", n.Decisions["next_step"].Cases)
	}
	if _, ok := w.Decisions["next_step"].Cases["clarify"]; !ok {
		t.Error("WithoutStage changed the original")
	}
	if n := w.WithoutStage("classify"); len(n.Decisions) != 0 || len(n.Stages["schedule_visit"].Inputs) != 1 {
		t.Errorf("after removing the deciding stage: %+v", n)
	}
}

// twoReviewsYAML: a plan reviewed twice, each review able to send it back.
// The plan takes both reviews as feedback, though only the second return
// comes after the second review.
const twoReviewsYAML = `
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
`

// A return input needs one return that comes after its stage, not every
// return: the first review's return leaves the second review's out.
func TestWorkflowReturnInputsSetBySomeReturns(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	w, err := ParseWorkflow([]byte(twoReviewsYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate(agents); err != nil {
		t.Fatalf("a return input only the later return sets: %v", err)
	}
	// Without the second review's return, nothing sets qa2.
	d := w.Decisions["next_step_2"]
	d.Cases = map[string]WorkflowCase{"pass": {Finish: "succeeded"}, "fail": {Finish: "failed"}}
	w.Decisions["next_step_2"] = d
	if err := w.Validate(agents); err == nil || !strings.Contains(err.Error(), "stage plan return input qa2: no return to plan comes after qa2") {
		t.Fatalf("a return input no return sets: %v", err)
	}
	// Nor anything at all once nothing returns.
	d = w.Decisions["next_step"]
	d.Cases = map[string]WorkflowCase{"issues": {Finish: "failed"}, "pass": {To: "qa2"}}
	w.Decisions["next_step"] = d
	if err := w.Validate(agents); err == nil || !strings.Contains(err.Error(), "declares return_inputs without a return route") {
		t.Fatalf("return inputs with no return: %v", err)
	}
}

// What used to be refused because it looked like it could not run: a stage
// after several branches runs with the one taken, several decisions may lead
// to one stage, and a stage may go back every time it is done.
func TestWorkflowMergesAndWaysBack(t *testing.T) {
	agents := []Agent{{Name: "coordinator"}}
	for _, tc := range []struct {
		name   string
		change func(w *Workflow)
	}{
		{"a stage after both branches", func(w *Workflow) {
			w.Stages["reply"] = WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output", "details": "stages.ask_for_details.output"}}
		}},
		{"two decisions to one stage", func(w *Workflow) {
			w.Stages["follow_up"] = WorkflowStage{Agent: "coordinator", Inputs: map[string]string{"visit": "stages.schedule_visit.output"}}
			w.Decisions["then"] = WorkflowDecision{From: "schedule_visit", Field: "next", Cases: map[string]WorkflowCase{"more": {To: "ask_for_details"}}}
		}},
		{"a branch that always goes back", func(w *Workflow) {
			s := w.Stages["ask_for_details"]
			s.Back = &WorkflowBack{To: "classify", MaxReturns: 3, OnLimit: "needs_attention"}
			w.Stages["ask_for_details"] = s
			c := w.Stages["classify"]
			c.ReturnInputs = map[string]string{"details": "previous.ask_for_details.output"}
			w.Stages["classify"] = c
		}},
		{"a stage that goes back to itself, then on", func(w *Workflow) {
			s := w.Stages["schedule_visit"]
			s.Back = &WorkflowBack{To: "schedule_visit", MaxReturns: 2, OnLimit: BackContinue}
			w.Stages["schedule_visit"] = s
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := visitRequests(t).Clone()
			tc.change(&w)
			if err := w.Validate(agents); err != nil {
				t.Fatal(err)
			}
		})
	}
	w := visitRequests(t).Clone()
	w.Decisions["then"] = WorkflowDecision{From: "schedule_visit", Field: "next", Cases: map[string]WorkflowCase{"more": {To: "ask_for_details"}}}
	if got := w.Guards("ask_for_details"); len(got) != 2 || got[0].Decision != "next_step" || got[1].Decision != "then" || got[1].Cases[0] != "more" {
		t.Fatalf("guards %+v", got)
	}
	if !w.Ancestors("ask_for_details")["schedule_visit"] {
		t.Fatal("a stage's ancestors miss the stage of its second decision")
	}
	if err := w.Validate(agents); err != nil {
		t.Fatal(err)
	}
	looped := visitRequests(t).Clone()
	s := looped.Stages["ask_for_details"]
	s.Back = &WorkflowBack{To: "classify", MaxReturns: 3, OnLimit: BackContinue}
	looped.Stages["ask_for_details"] = s
	if !looped.ReturnsTo("classify") || looped.ReturnsTo("schedule_visit") {
		t.Fatal("ReturnsTo misses the way back, or sees one that is not there")
	}
	if c := looped.Clone(); c.Stages["ask_for_details"].Back == s.Back {
		t.Fatal("a clone shares the way back")
	}
	if got := looped.WithoutStage("classify").Stages["ask_for_details"].Back; got != nil {
		t.Fatalf("the way back outlived its stage: %+v", got)
	}
	b, err := yaml.Marshal(WorkflowStage{Agent: "a", Inputs: map[string]string{}, Back: &WorkflowBack{To: "plan", MaxReturns: 3, OnLimit: BackContinue}})
	if err != nil || !strings.Contains(string(b), "back:\n    to: plan\n    max_returns: 3\n    on_limit: continue") {
		t.Fatalf("yaml %s, %v", b, err)
	}
}
