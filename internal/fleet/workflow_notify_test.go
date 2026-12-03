package fleet

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestNotifyTextFillsItsPlaceholders(t *testing.T) {
	inputs := map[string]json.RawMessage{
		"review": json.RawMessage(`{"summary":"flaky","score":3,"ok":false,"files":["a.go","b.go"],"by":{"name":"Ann"},"none":null}`),
		"event":  json.RawMessage(`"plain"`),
	}
	for msg, want := range map[string]string{
		"":                               "triage reached tell",
		"   ":                            "triage reached tell",
		"{{review.summary}}":             "flaky",
		"{{ review.summary }}!":          "flaky!",
		"{{review.score}}/{{review.ok}}": "3/false",
		"{{review.files.1}}":             "b.go",
		"{{review.files}}":               `["a.go","b.go"]`,
		"{{review.by}}":                  `{"name":"Ann"}`,
		"{{review.by.name}}":             "Ann",
		"[{{review.none}}]":              "[]",
		"[{{review.nope}}]":              "[]",
		"[{{review.files.9}}]":           "[]",
		"[{{review.summary.x}}]":         "[]",
		"[{{other}}]":                    "[]",
		"{{event}}":                      "plain",
		"{{ broken":                      "{{ broken",
	} {
		if got := (WorkflowNotify{Message: msg}).Text("triage", "tell", inputs); got != want {
			t.Errorf("%q: got %q, want %q", msg, got, want)
		}
	}
	long := strings.Repeat("é", MaxNotifyTextLen)
	got := (WorkflowNotify{Message: "{{event}}"}).Text("w", "s", map[string]json.RawMessage{"event": json.RawMessage(`"` + long + `"`)})
	if len(got) > MaxNotifyTextLen || !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "éé") {
		t.Fatalf("clipped to %d bytes: %q…", len(got), got[:10])
	}
}

func TestNotifyStageValidation(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	base := func() Workflow {
		return Workflow{Name: "w", EntryStage: "review", Stages: map[string]WorkflowStage{
			"review": {Agent: "worker", Inputs: map[string]string{"event": "run.trigger_payload"}},
			"tell":   {Inputs: map[string]string{"review": "stages.review.output"}, Notify: &WorkflowNotify{Message: "{{review.summary}} for {{review.by}}"}},
		}}
	}
	if err := base().Validate(agents); err != nil {
		t.Fatalf("a notify stage: %v", err)
	}
	// The usual one: a decision's case runs it, with no input of its own.
	w := base()
	w.Stages["tell"] = WorkflowStage{Notify: &WorkflowNotify{}}
	w.Decisions = map[string]WorkflowDecision{"verdict": {From: "review", Field: "verdict", Cases: map[string]WorkflowCase{"human": {To: "tell"}, "fine": {Finish: "succeeded"}}}}
	if err := w.Validate(agents); err != nil {
		t.Fatalf("a case's notify stage: %v", err)
	}
	// It may start the workflow.
	w = Workflow{Name: "w", EntryStage: "tell", Stages: map[string]WorkflowStage{"tell": {Inputs: map[string]string{"event": "run.trigger_payload"}, Notify: &WorkflowNotify{Message: "{{event.title}}"}}}}
	if err := w.Validate(agents); err != nil {
		t.Fatalf("an entry notify stage: %v", err)
	}
	for name, change := range map[string]func(w *Workflow){
		"with an agent":     func(w *Workflow) { s := w.Stages["tell"]; s.Agent = "worker"; w.Stages["tell"] = s },
		"with instructions": func(w *Workflow) { s := w.Stages["tell"]; s.Prompt = "do"; w.Stages["tell"] = s },
		"with feedback": func(w *Workflow) {
			s := w.Stages["tell"]
			s.ReturnInputs = map[string]string{"x": "previous.review.output"}
			w.Stages["tell"] = s
		},
		"with routes": func(w *Workflow) { s := w.Stages["tell"]; s.SwitchOn = "output.x"; w.Stages["tell"] = s },
		"naming a stray input": func(w *Workflow) {
			s := w.Stages["tell"]
			s.Notify = &WorkflowNotify{Message: "{{reviw.summary}}"}
			w.Stages["tell"] = s
		},
		"too long": func(w *Workflow) {
			s := w.Stages["tell"]
			s.Notify = &WorkflowNotify{Message: strings.Repeat("x", MaxNotifyMessageLen+1)}
			w.Stages["tell"] = s
		},
		"decided on": func(w *Workflow) {
			w.Stages["next"] = WorkflowStage{Agent: "worker"}
			w.Decisions = map[string]WorkflowDecision{"d": {From: "tell", Field: "x", Cases: map[string]WorkflowCase{"a": {To: "next"}}}}
		},
	} {
		w := base()
		change(&w)
		if err := w.Validate(agents); err == nil {
			t.Errorf("a notify stage %s was taken", name)
		}
	}
	// A notify stage keeps its own message on Clone.
	w = base()
	c := w.Clone()
	c.Stages["tell"].Notify.Message = "changed"
	if w.Stages["tell"].Notify.Message == "changed" {
		t.Fatal("Clone shares the notify message")
	}
	// Its YAML says notify and no agent.
	b, err := yaml.Marshal(base())
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseWorkflow(b)
	if err != nil || back.Stages["tell"].Notify == nil || back.Stages["tell"].Agent != "" || strings.Contains(string(b), `agent: ""`) {
		t.Fatalf("YAML %s: %v %+v", b, err, back.Stages["tell"])
	}
}
