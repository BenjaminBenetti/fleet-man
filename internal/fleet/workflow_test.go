package fleet

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// A workflow may start with several stages, but not with one that reads nothing.
func TestWorkflowStarts(t *testing.T) {
	agents := []Agent{{Name: "a"}}
	stages := func(second map[string]string) Workflow {
		return Workflow{Name: "wf", EntryStage: "one", Stages: map[string]WorkflowStage{
			"one":  {Agent: "a"},
			"two":  {Agent: "a", Inputs: second},
			"join": {Agent: "a", Inputs: map[string]string{"one": "stages.one.output", "two": "stages.two.output"}},
		}}
	}
	if err := stages(map[string]string{"event": "run.trigger_payload"}).Validate(agents); err != nil {
		t.Errorf("a second stage that reads the payload: %v", err)
	}
	if err := stages(map[string]string{"first": "stages.one.output", "event": "run.trigger_payload"}).Validate(agents); err != nil {
		t.Errorf("a stage that reads a result and the payload: %v", err)
	}
	err := stages(nil).Validate(agents)
	if err == nil || !strings.Contains(err.Error(), "stage two has no inputs") {
		t.Errorf("a stage that reads nothing: %v", err)
	}
	w := stages(map[string]string{"event": "run.trigger_payload"})
	w.EntryStage = "join"
	if err := w.Validate(agents); err == nil {
		t.Error("accepted an entry that waits for other stages")
	}
}

func TestWorkflowYAMLStrictAndScoped(t *testing.T) {
	data, err := os.ReadFile("../../plan/examples/review-brief.yaml")
	if err != nil {
		t.Fatal(err)
	}
	agents := []Agent{{Name: "summarizer"}, {Name: "code-reviewer"}, {Name: "test-reviewer"}, {Name: "review-combiner"}}
	valid := string(data)
	w, err := ParseWorkflow(data)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.Validate(agents); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{"max_returns: 2", "max_returns: 1.5"},
		{"max_returns: 2", "max_returns: 0"},
		{"entry_stage: summarize", "entry_stage: summarize\nentry_stage: combine"},
		{"switch_on:", "switch_onn:"},
		{"agent: summarizer", "agent: missing"},
		{"agent: test-reviewer", "agent: test-reviewer\n    depends_on: [summarize]"},
		{"code_review: previous.code_review.output", "event: previous.code_review.output"},
		{"event: run.trigger_payload", "event: previous.combine.output"},
		{"return_to: summarize", "return_to: missing"},
		{"previous.test_review.output", "stages.test_review.output"},
		{"name: Review brief", "name: Review brief\n---\nname: second"},
	} {
		raw := strings.Replace(valid, tc[0], tc[1], 1)
		if raw == valid {
			t.Fatalf("test fixture is missing %q", tc[0])
		}
		w, err := ParseWorkflow([]byte(raw))
		if err == nil {
			err = w.Validate(agents)
		}
		if err == nil {
			t.Errorf("accepted invalid change %q → %q", tc[0], tc[1])
		}
	}
}

// A memory limit is from 0, none, up to the cap, and survives YAML.
func TestWorkflowMemoryLimit(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	w := Workflow{Name: "w", EntryStage: "a", Stages: map[string]WorkflowStage{"a": {Agent: "worker", Inputs: map[string]string{"e": "run.trigger_payload"}}}}
	for _, gb := range []float64{0, 0.5, 16, MaxWorkflowMemoryLimitGB} {
		w.MemoryLimitGB = gb
		if err := w.Validate(agents); err != nil {
			t.Errorf("%v GB: %v", gb, err)
		}
	}
	for _, gb := range []float64{-1, MaxWorkflowMemoryLimitGB + 1, math.NaN(), math.Inf(1)} {
		w.MemoryLimitGB = gb
		if err := w.Validate(agents); err == nil {
			t.Errorf("%v GB was taken", gb)
		}
	}
	back, err := ParseWorkflow([]byte("name: w\nentry_stage: a\nmemory_limit_gb: 12.5\nstages:\n  a: {agent: worker, inputs: {e: run.trigger_payload}}\n"))
	if err != nil || back.MemoryLimitGB != 12.5 {
		t.Fatalf("parsed %v, %v", back.MemoryLimitGB, err)
	}
	w.MemoryLimitGB = 0
	if b, err := yaml.Marshal(w); err != nil || strings.Contains(string(b), "memory_limit") {
		t.Fatalf("no limit is written as %s, %v", b, err)
	}
}

func TestWorkflowStageTimeout(t *testing.T) {
	agents := []Agent{{Name: "worker"}}
	w := Workflow{Name: "w", EntryStage: "a", Stages: map[string]WorkflowStage{"a": {Agent: "worker", Inputs: map[string]string{"e": "run.trigger_payload"}}}}
	for _, m := range []int{0, 1, 90, MaxWorkflowStageTimeoutMinutes} {
		w.StageTimeoutMinutes = m
		if err := w.Validate(agents); err != nil {
			t.Errorf("%d minutes: %v", m, err)
		}
	}
	for _, m := range []int{-1, MaxWorkflowStageTimeoutMinutes + 1} {
		w.StageTimeoutMinutes = m
		if err := w.Validate(agents); err == nil {
			t.Errorf("%d minutes was taken", m)
		}
	}
	back, err := ParseWorkflow([]byte("name: w\nentry_stage: a\nstage_timeout_minutes: 240\nstages:\n  a: {agent: worker, inputs: {e: run.trigger_payload}}\n"))
	if err != nil || back.StageTimeoutMinutes != 240 {
		t.Fatalf("parsed %v, %v", back.StageTimeoutMinutes, err)
	}
	w.StageTimeoutMinutes = 0
	if b, err := yaml.Marshal(w); err != nil || strings.Contains(string(b), "stage_timeout") {
		t.Fatalf("the default is written as %s, %v", b, err)
	}
}

func TestParseStageTimeout(t *testing.T) {
	for text, want := range map[string]int{"": 0, "0": 0, "12h": 720, " 90M ": 90, "1h30m": 90, "2 h 15": 135, "45": 45, "720h": MaxWorkflowStageTimeoutMinutes} {
		if got, err := ParseStageTimeout(text); err != nil || got != want {
			t.Errorf("ParseStageTimeout(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"721h", "h", "1.5h", "-5", "2d", "soon", "99999999999999999999"} {
		if got, err := ParseStageTimeout(text); err == nil {
			t.Errorf("ParseStageTimeout(%q) = %d", text, got)
		}
	}
	for d, want := range map[time.Duration]string{12 * time.Hour: "12h", 90 * time.Minute: "1h30m", 45 * time.Minute: "45m", 30 * time.Second: "30s", 2*time.Hour + 5*time.Second: "2h0m5s"} {
		if got := FormatTimeout(d); got != want {
			t.Errorf("FormatTimeout(%v) = %q, want %q", d, got, want)
		}
	}
	for _, m := range []int{720, 90, 45, 1} {
		if got, err := ParseStageTimeout(FormatTimeout(time.Duration(m) * time.Minute)); err != nil || got != m {
			t.Errorf("%d minutes does not read back: %d, %v", m, got, err)
		}
	}
}
