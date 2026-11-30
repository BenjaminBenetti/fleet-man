package fleet

import (
	"os"
	"strings"
	"testing"
)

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
