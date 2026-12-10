package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
)

// A workflow exported to a file and imported back into its fleet under
// another name adds no agent and no trigger: the fleet has them already.
// The user's own triggers, assigned or new in the import dialog, start it.
func TestWorkflowExportAndImport(t *testing.T) {
	d, c := triggerFleet(t)
	path := filepath.Join(t.TempDir(), "other.fleet-workflow.yaml")
	if _, werr := c.call("workflow.export", map[string]any{"fleet": "alpha", "name": "Other", "path": path}); werr != nil {
		t.Fatal(werr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kind: fleet-workflow", "name: notifier", "name: weekly", "script: test -s queue"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("the file lacks %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "coordinator") || strings.Contains(string(data), "nightly") {
		t.Fatalf("the file has an agent or trigger its workflow does not use:\n%s", data)
	}

	raw, werr := c.call("workflow.inspect", map[string]any{"fleet": "alpha", "path": path})
	if werr != nil {
		t.Fatal(werr)
	}
	var plan struct {
		Text     string
		Taken    bool
		Workflow struct{ Name, EntryStage string }
		Agents   []struct {
			Name   string
			Agent  *struct{ Command string }
			Same   string
			Choice struct{ Use, Create string }
		}
		Triggers []struct {
			Trigger struct{ Name, Script string }
			Same    string
			Choice  struct{ Add bool }
		}
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Text != string(data) || !plan.Taken || plan.Workflow.EntryStage != "only" {
		t.Fatalf("plan %s", raw)
	}
	if len(plan.Agents) != 1 || plan.Agents[0].Same != "notifier" || plan.Agents[0].Choice.Use != "notifier" || plan.Agents[0].Agent == nil || plan.Agents[0].Agent.Command != "true" {
		t.Fatalf("agents %s", raw)
	}
	if len(plan.Triggers) != 1 || plan.Triggers[0].Same != "weekly" || plan.Triggers[0].Choice.Add || plan.Triggers[0].Trigger.Script != "test -s queue" {
		t.Fatalf("triggers %s", raw)
	}

	before := settingsOf(d)
	links := []map[string]any{{"attach": "nightly", "was": asSeen(t, d, "nightly")}, {"create": inbound}}
	raw, werr = c.call("workflow.import", map[string]any{"fleet": "alpha", "text": plan.Text, "choices": map[string]any{"name": "Copy"}, "triggers": links})
	if werr != nil {
		t.Fatal(werr)
	}
	var got struct {
		Warnings []string
		Result   struct {
			Workflow string
			Agents   []struct{ As string }
			Triggers []struct {
				Added bool
				Same  string
			}
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Result.Workflow != "Copy" || got.Result.Agents[0].As != "notifier" || got.Result.Triggers[0].Added {
		t.Fatalf("import said %s (%v)", raw, err)
	}
	after := settingsOf(d)
	if len(after.GetWorkflows()) != 2 || after.GetWorkflows()[1].GetName() != "Copy" || after.GetWorkflows()[1].GetStages()["only"].GetAgent() != "notifier" {
		t.Fatalf("workflows %v", after.GetWorkflows())
	}
	if len(after.GetAgents()) != len(before.GetAgents()) {
		t.Fatalf("added an agent: %v", after.GetAgents())
	}
	if !proto.Equal(triggerOf(before, "weekly"), triggerOf(after, "weekly")) {
		t.Fatalf("weekly changed: %v", triggerOf(after, "weekly"))
	}
	if n := triggerOf(after, "nightly"); n.GetWorkflow() != "Copy" || len(n.GetAgentNames()) != 0 {
		t.Fatalf("nightly %v", n)
	}
	if n := triggerOf(after, "inbound-mail"); n.GetWorkflow() != "Copy" {
		t.Fatalf("inbound-mail %v", n)
	}
	if len(after.GetTriggers()) != len(before.GetTriggers())+1 {
		t.Fatalf("triggers %v", after.GetTriggers())
	}

	// Again under that name, without replacing it: nothing changes.
	if _, werr := c.call("workflow.import", map[string]any{"fleet": "alpha", "text": plan.Text, "choices": map[string]any{"name": "Copy", "triggers": map[string]any{"weekly": map[string]any{"add": true, "name": "weekly-2"}}}}); werr == nil || !strings.Contains(werr.Message, "already exists") {
		t.Fatalf("imported over a stored workflow: %v", werr)
	}
	if !proto.Equal(after, settingsOf(d)) {
		t.Fatal("a refused import changed the fleet")
	}
}

// A file that is not an export, or too large, is refused as it is read.
func TestWorkflowInspectRefuses(t *testing.T) {
	_, c := triggerFleet(t)
	dir := t.TempDir()
	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, []byte(strings.Repeat("#", 5<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []map[string]any{
		{"fleet": "alpha", "path": big},
		{"fleet": "alpha", "path": "relative.yaml"},
		{"fleet": "alpha", "text": "kind: something\n"},
		{"fleet": "nope", "text": "name: a\nentry_stage: b\nstages: {b: {agent: x, inputs: {e: run.trigger_payload}}}\n"},
	} {
		if _, werr := c.call("workflow.inspect", p); werr == nil {
			t.Errorf("read %v", p)
		}
	}
	if _, werr := c.call("workflow.export", map[string]any{"fleet": "alpha", "name": "Other", "path": "relative.yaml"}); werr == nil {
		t.Error("wrote to a relative path")
	}
}
