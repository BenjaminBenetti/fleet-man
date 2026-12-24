package bridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// visitRequests is a draft as the editor sends it: protojson field names.
func visitRequests() map[string]any {
	return map[string]any{
		"name": "Visit requests", "entryStage": "classify",
		"stages": map[string]any{
			"classify":        map[string]any{"agent": "coordinator", "prompt": "Decide what the request needs.\nSay \"why\".", "inputs": map[string]string{"request": "run.trigger_payload"}},
			"schedule_visit":  map[string]any{"agent": "coordinator", "prompt": "Propose two slots.", "inputs": map[string]string{"request": "run.trigger_payload", "triage": "stages.classify.output"}},
			"ask_for_details": map[string]any{"agent": "coordinator", "inputs": map[string]string{"triage": "stages.classify.output"}},
		},
		"decisions": map[string]any{"next_step": map[string]any{"from": "classify", "field": "next_step", "cases": map[string]any{
			"book":    map[string]any{"meaning": "Address and dates given.", "to": "schedule_visit"},
			"clarify": map[string]any{"meaning": "Something is missing.", "to": "ask_for_details"},
			"archive": map[string]any{"meaning": "Nothing to do.", "finish": "succeeded"},
		}}},
	}
}

// What the editor does with a decision and stage instructions reaches the
// fleet's settings, YAML and back, and the brief it previews.
func TestWorkflowDecisionsThroughTheBridge(t *testing.T) {
	d := startDaemon(t)
	d.mu.Lock()
	d.state.Fleets["alpha"].Settings.Agents = []*fleetgrpc.Agent{{Name: "coordinator", SystemPrompt: "You coordinate visits."}}
	d.mu.Unlock()
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", func(d json.RawMessage) bool { return strings.Contains(string(d), "coordinator") })

	draft := visitRequests()
	if res, werr := c.call("workflow.validate", map[string]any{"fleet": "alpha", "item": draft}); werr != nil || string(res) != `{"error":""}` {
		t.Fatalf("validate: %s %v", res, werr)
	}
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": draft, "base": nil}); werr != nil {
		t.Fatal(werr)
	}
	d.mu.Lock()
	saved := d.state.Fleets["alpha"].Settings.Workflows[0]
	d.mu.Unlock()
	if saved.GetStages()["classify"].GetPrompt() != "Decide what the request needs.\nSay \"why\"." || saved.GetDecisions()["next_step"].GetCases()["book"].GetTo() != "schedule_visit" || saved.GetDecisions()["next_step"].GetCases()["archive"].GetMeaning() != "Nothing to do." {
		t.Fatalf("saved %v", saved)
	}

	res, werr := c.call("workflow.yaml", map[string]any{"item": draft})
	if werr != nil {
		t.Fatal(werr)
	}
	var y struct{ YAML string }
	if err := json.Unmarshal(res, &y); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"decisions:\n  next_step:\n    from: classify\n    field: next_step\n", "prompt: |-\n      Decide what the request needs.\n      Say \"why\".", "meaning: Address and dates given.\n        to: schedule_visit"} {
		if !strings.Contains(y.YAML, want) {
			t.Errorf("YAML lacks %q:\n%s", want, y.YAML)
		}
	}
	res, werr = c.call("workflow.parse", map[string]any{"yaml": y.YAML})
	if werr != nil {
		t.Fatal(werr)
	}
	if !strings.Contains(string(res), `"from":"classify"`) || !strings.Contains(string(res), `"meaning":"Something is missing."`) || !strings.Contains(string(res), `"prompt":"Propose two slots."`) {
		t.Fatalf("parsed %s", res)
	}

	res, werr = c.call("workflow.brief", map[string]any{"item": draft, "stage": "classify"})
	if werr != nil {
		t.Fatal(werr)
	}
	var brief struct{ Text string }
	_ = json.Unmarshal(res, &brief)
	if !strings.Contains(brief.Text, "Instructions for this stage:\nDecide what the request needs.") || !strings.Contains(brief.Text, "- \"clarify\": Something is missing.\n  If you choose it, Fleet runs stage ask_for_details next.") {
		t.Fatalf("brief %s", brief.Text)
	}

	// Two branches may meet again, and a stage may go back every time.
	stages := draft["stages"].(map[string]any)
	stages["reply"] = map[string]any{"agent": "coordinator", "inputs": map[string]string{"a": "stages.schedule_visit.output", "b": "stages.ask_for_details.output"}}
	stages["ask_for_details"].(map[string]any)["back"] = map[string]any{"to": "classify", "maxReturns": 2, "onLimit": "continue"}
	res, werr = c.call("workflow.validate", map[string]any{"fleet": "alpha", "item": draft})
	if werr != nil || string(res) != `{"error":""}` {
		t.Fatalf("join and way back: %s %v", res, werr)
	}
	res, werr = c.call("workflow.yaml", map[string]any{"item": draft})
	if werr != nil || !strings.Contains(string(res), `back:\n      to: classify\n      max_returns: 2\n      on_limit: continue`) {
		t.Fatalf("way back as YAML: %s %v", res, werr)
	}
	// A way back to a later stage is refused with a reason the editor shows.
	stages["schedule_visit"].(map[string]any)["back"] = map[string]any{"to": "reply", "maxReturns": 2, "onLimit": "failed"}
	res, werr = c.call("workflow.validate", map[string]any{"fleet": "alpha", "item": draft})
	if werr != nil || !strings.Contains(string(res), "not schedule_visit or a stage before it") {
		t.Fatalf("way back to a later stage: %s %v", res, werr)
	}
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": draft, "base": visitRequests()}); werr == nil || !strings.Contains(werr.Message, "not schedule_visit or a stage before it") {
		t.Fatalf("saved a way back to a later stage: %v", werr)
	}
}

// A stage that starts another workflow goes through YAML and back, and the
// editor hears of a workflow the fleet does not have before it is saved.
func TestWorkflowStartStageThroughTheBridge(t *testing.T) {
	_, c := triggerFleet(t)
	draft := newWorkflow("Hand over")
	stages := draft["stages"].(map[string]any)
	starting := func(name string) {
		stages["go"] = map[string]any{"start": map[string]string{"workflow": name}, "inputs": map[string]string{"plan": "stages.triage.output"}}
	}
	for name, want := range map[string]string{"Other": "", "Hand over": "", "Gone": `stage go starts workflow \"Gone\", which the fleet does not have`} {
		starting(name)
		res, werr := c.call("workflow.validate", map[string]any{"fleet": "alpha", "item": draft})
		if werr != nil || string(res) != `{"error":"`+want+`"}` {
			t.Fatalf("%s: %s %v", name, res, werr)
		}
	}
	starting("Gone")
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": draft, "base": nil}); werr == nil || !strings.Contains(werr.Message, "the fleet does not have") {
		t.Fatalf("saved a start of a missing workflow: %v", werr)
	}
	starting("Other")
	res, werr := c.call("workflow.yaml", map[string]any{"item": draft})
	var y struct{ YAML string }
	if werr != nil || json.Unmarshal(res, &y) != nil || !strings.Contains(y.YAML, "start:\n      workflow: Other\n") {
		t.Fatalf("yaml: %s %v", res, werr)
	}
	res, werr = c.call("workflow.parse", map[string]any{"yaml": y.YAML})
	if werr != nil || !strings.Contains(string(res), `"start":{"workflow":"Other","wait":false}`) {
		t.Fatalf("parsed: %s %v", res, werr)
	}
}
