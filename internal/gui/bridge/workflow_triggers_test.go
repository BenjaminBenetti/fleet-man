package bridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// triggerFleet is alpha with two agents, a workflow "Other" and three
// triggers: nightly starts an agent, weekly starts Other, and unrelated starts
// both agents and is never touched.
func triggerFleet(t *testing.T) (*fakeDaemon, *client) {
	t.Helper()
	d := startDaemon(t)
	d.mu.Lock()
	s := d.state.Fleets["alpha"].Settings
	s.Agents = []*fleetgrpc.Agent{{Name: "coordinator", Command: "true"}, {Name: "notifier", Command: "true"}}
	s.Workflows = []*fleetgrpc.Workflow{{Name: "Other", EntryStage: "only", Stages: map[string]*fleetgrpc.WorkflowStage{"only": {Agent: "notifier", Inputs: map[string]string{"event": "run.trigger_payload"}}}}}
	s.Triggers = []*fleetgrpc.Trigger{
		{Name: "nightly", Type: "schedule", Cron: "0 2 * * *", Prompt: "Sweep the inbox.", Disabled: true, AgentNames: []string{"coordinator"}},
		{Name: "weekly", Type: "bash", Cron: "0 9 * * 1", Script: "test -s queue", AgentNames: nil, Workflow: "Other"},
		{Name: "unrelated", Type: "webhook", WebhookName: "ci", FilterType: "regex", Regex: "failed", Prompt: "Look.", AgentNames: []string{"coordinator", "notifier"}},
	}
	d.mu.Unlock()
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", func(d json.RawMessage) bool { return strings.Contains(string(d), "unrelated") })
	return d, c
}

// newWorkflow is a one-stage draft named name, as the editor sends it.
func newWorkflow(name string) map[string]any {
	return map[string]any{"name": name, "entryStage": "triage", "stages": map[string]any{
		"triage": map[string]any{"agent": "coordinator", "prompt": "Sort it.", "inputs": map[string]string{"event": "run.trigger_payload"}},
	}}
}

// asSeen is a stored trigger as the renderer has it: protojson.
func asSeen(t *testing.T, d *fakeDaemon, name string) json.RawMessage {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range d.state.Fleets["alpha"].Settings.Triggers {
		if x.GetName() == name {
			raw, err := protojson.Marshal(x)
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
	t.Fatalf("no trigger %s", name)
	return nil
}

func settingsOf(d *fakeDaemon) *fleetgrpc.FleetSettings {
	d.mu.Lock()
	defer d.mu.Unlock()
	return proto.CloneOf(d.state.Fleets["alpha"].Settings)
}

func triggerOf(s *fleetgrpc.FleetSettings, name string) *fleetgrpc.Trigger {
	for _, x := range s.GetTriggers() {
		if x.GetName() == name {
			return x
		}
	}
	return nil
}

var inbound = map[string]any{"name": "inbound-mail", "type": "webhook", "webhookName": "mail", "filterType": "jsonpath", "jsonPath": "$.kind", "jsonValue": "visit", "prompt": "A visit request came in.", "cron": "0 * * * *", "agentNames": []string{"notifier"}}

// A new workflow saved with an assigned trigger of agents, one of another
// workflow and a new webhook trigger: all three start it, each keeps its own
// fields, and nothing else in the fleet changes.
func TestWorkflowSaveAssignsTriggers(t *testing.T) {
	d, c := triggerFleet(t)
	before := settingsOf(d)
	links := []map[string]any{
		{"attach": "nightly", "was": asSeen(t, d, "nightly")},
		{"attach": "weekly", "was": asSeen(t, d, "weekly")},
		{"create": inbound},
	}
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": newWorkflow("Visit requests"), "base": nil, "triggers": links}); werr != nil {
		t.Fatal(werr)
	}
	after := settingsOf(d)
	if len(after.GetWorkflows()) != 2 || after.GetWorkflows()[1].GetName() != "Visit requests" {
		t.Fatalf("workflows %v", after.GetWorkflows())
	}
	for _, name := range []string{"nightly", "weekly"} {
		was, now := triggerOf(before, name), triggerOf(after, name)
		if now.GetWorkflow() != "Visit requests" || len(now.GetAgentNames()) != 0 {
			t.Fatalf("%s starts %q %v", name, now.GetWorkflow(), now.GetAgentNames())
		}
		// Only the target changed: type, schedule, script, prompt, enabled state, name.
		was.Workflow, was.AgentNames = now.GetWorkflow(), nil
		if !proto.Equal(was, now) {
			t.Fatalf("%s changed beyond its target:\n was %v\n now %v", name, was, now)
		}
	}
	got := triggerOf(after, "inbound-mail")
	if got.GetWorkflow() != "Visit requests" || len(got.GetAgentNames()) != 0 || got.GetJsonPath() != "$.kind" || got.GetJsonValue() != "visit" || got.GetPrompt() != "A visit request came in." || got.GetCron() != "" {
		t.Fatalf("created %v", got)
	}
	if !proto.Equal(triggerOf(before, "unrelated"), triggerOf(after, "unrelated")) || !proto.Equal(before.GetAgents()[0], after.GetAgents()[0]) || !after.GetClaudeCodeMount() {
		t.Fatalf("unrelated settings changed: %v", after)
	}
	if names := []string{after.GetTriggers()[0].GetName(), after.GetTriggers()[1].GetName(), after.GetTriggers()[2].GetName(), after.GetTriggers()[3].GetName()}; strings.Join(names, ",") != "nightly,weekly,unrelated,inbound-mail" {
		t.Fatalf("order %v", names)
	}
}

// What another client changes on an assigned trigger meanwhile stays: only the
// target is the editor's.
func TestWorkflowSaveKeepsOthersChangesToATrigger(t *testing.T) {
	d, c := triggerFleet(t)
	was := asSeen(t, d, "nightly")
	d.mu.Lock()
	d.conflict = func(st *fleetgrpc.State) {
		n := triggerOf(st.Fleets["alpha"].Settings, "nightly")
		n.Cron, n.Prompt, n.Disabled = "30 3 * * *", "Sweep it twice.", false
	}
	d.mu.Unlock()
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": newWorkflow("Visit requests"), "base": nil, "triggers": []map[string]any{{"attach": "nightly", "was": was}}}); werr != nil {
		t.Fatal(werr)
	}
	n := triggerOf(settingsOf(d), "nightly")
	if n.GetWorkflow() != "Visit requests" || n.GetCron() != "30 3 * * *" || n.GetPrompt() != "Sweep it twice." || n.GetDisabled() {
		t.Fatalf("nightly %v", n)
	}
}

// A save that cannot make every trigger change makes none, and saves no
// workflow: no trigger is left starting a workflow that is not stored, or a
// graph other than the one in the editor.
func TestWorkflowSaveRefusesStaleTriggerChanges(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(*fleetgrpc.FleetSettings)
		links   func(*testing.T, *fakeDaemon) []map[string]any
		want    string
	}{{
		name:    "retargeted elsewhere meanwhile",
		prepare: func(s *fleetgrpc.FleetSettings) { triggerOf(s, "nightly").AgentNames = []string{"notifier"} },
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			var seen map[string]any
			_ = json.Unmarshal(asSeen(t, d, "nightly"), &seen)
			seen["agentNames"] = []string{"coordinator"}
			return []map[string]any{{"create": inbound}, {"attach": "nightly", "was": seen}}
		},
		want: `Trigger "nightly" now starts agent "notifier"`,
	}, {
		name: "deleted meanwhile",
		prepare: func(s *fleetgrpc.FleetSettings) {
			s.Triggers = s.Triggers[1:]
		},
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			return []map[string]any{{"create": inbound}, {"attach": "nightly", "was": map[string]any{"name": "nightly", "agentNames": []string{"coordinator"}}}}
		},
		want: `Trigger "nightly" was deleted`,
	}, {
		name: "a new trigger the daemon refuses",
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			return []map[string]any{{"attach": "nightly", "was": asSeen(t, d, "nightly")}, {"create": map[string]any{"name": "broken", "type": "schedule", "cron": "every day"}}}
		},
		want: `trigger "broken"`,
	}, {
		name: "a new trigger's name is taken",
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			return []map[string]any{{"attach": "nightly", "was": asSeen(t, d, "nightly")}, {"create": map[string]any{"name": "unrelated", "type": "schedule", "cron": "0 1 * * *"}}}
		},
		want: `trigger "unrelated" already exists`,
	}, {
		name: "assigned without what it replaces",
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			return []map[string]any{{"attach": "nightly"}}
		},
		want: "needs the target it was confirmed with",
	}, {
		name: "neither assigned nor new",
		links: func(t *testing.T, d *fakeDaemon) []map[string]any {
			return []map[string]any{{"attach": "nightly", "create": inbound}}
		},
		want: "either assigns a stored trigger or adds a new one",
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, c := triggerFleet(t)
			links := tc.links(t, d)
			if tc.prepare != nil {
				d.mu.Lock()
				tc.prepare(d.state.Fleets["alpha"].Settings)
				d.mu.Unlock()
			}
			before := settingsOf(d)
			_, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": newWorkflow("Visit requests"), "base": nil, "triggers": links})
			if werr == nil || !strings.Contains(werr.Message, tc.want) {
				t.Fatalf("got %v, want %q", werr, tc.want)
			}
			if after := settingsOf(d); !proto.Equal(before, after) {
				t.Fatalf("a refused save changed the settings:\n%v\n%v", before, after)
			}
		})
	}
}

// A saved workflow that changed in another editor refuses its trigger changes
// with its graph; one whose stored graph is the editor's base takes them, and
// a trigger already starting it is left as it is.
func TestWorkflowSaveTriggersOfASavedWorkflow(t *testing.T) {
	d, c := triggerFleet(t)
	other := map[string]any{"name": "Other", "entryStage": "only", "stages": map[string]any{"only": map[string]any{"agent": "notifier", "inputs": map[string]string{"event": "run.trigger_payload"}}}}
	edited := map[string]any{"name": "Other", "entryStage": "only", "stages": map[string]any{"only": map[string]any{"agent": "coordinator", "inputs": map[string]string{"event": "run.trigger_payload"}}}}
	stale := map[string]any{"name": "Other", "entryStage": "only", "stages": map[string]any{"only": map[string]any{"agent": "coordinator", "prompt": "older", "inputs": map[string]string{"event": "run.trigger_payload"}}}}
	links := []map[string]any{{"attach": "nightly", "was": asSeen(t, d, "nightly")}, {"attach": "weekly", "was": asSeen(t, d, "weekly")}}

	before := settingsOf(d)
	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": edited, "base": stale, "triggers": links}); werr == nil || !strings.Contains(werr.Message, "changed in another editor") {
		t.Fatalf("stale base: %v", werr)
	}
	if !proto.Equal(before, settingsOf(d)) {
		t.Fatal("a stale save changed the settings")
	}

	if _, werr := c.call("workflow.save", map[string]any{"fleet": "alpha", "item": edited, "base": other, "triggers": links}); werr != nil {
		t.Fatal(werr)
	}
	after := settingsOf(d)
	if after.GetWorkflows()[0].GetStages()["only"].GetAgent() != "coordinator" || triggerOf(after, "nightly").GetWorkflow() != "Other" || !proto.Equal(triggerOf(before, "weekly"), triggerOf(after, "weekly")) {
		t.Fatalf("after %v", after)
	}
}

// trigger.check refuses what adding the trigger would, answers it as it would
// be stored, and changes nothing.
func TestTriggerCheck(t *testing.T) {
	d, c := triggerFleet(t)
	before := settingsOf(d)
	res, werr := c.call("trigger.check", map[string]any{"fleet": "alpha", "item": inbound})
	if werr != nil {
		t.Fatal(werr)
	}
	var got map[string]any
	if err := json.Unmarshal(res, &got); err != nil {
		t.Fatal(err)
	}
	if got["name"] != "inbound-mail" || got["cron"] != "" || got["workflow"] != "" || len(got["agentNames"].([]any)) != 0 || got["jsonPath"] != "$.kind" {
		t.Fatalf("checked %s", res)
	}
	for item, want := range map[string]map[string]any{
		"must have 5 fields":    {"name": "x", "type": "schedule", "cron": "every day"},
		"already exists":        {"name": "nightly", "type": "schedule", "cron": "0 1 * * *"},
		"bash script is empty":  {"name": "y", "type": "bash", "cron": "0 1 * * *"},
		"webhook name is empty": {"name": "z", "type": "webhook", "filterType": "regex", "regex": "a"},
	} {
		if _, werr := c.call("trigger.check", map[string]any{"fleet": "alpha", "item": want}); werr == nil || !strings.Contains(werr.Message, item) {
			t.Fatalf("%s: %v", item, werr)
		}
	}
	if _, werr := c.call("trigger.check", map[string]any{"fleet": "nowhere", "item": inbound}); werr == nil {
		t.Fatal("checked in a fleet that is not there")
	}
	if !proto.Equal(before, settingsOf(d)) {
		t.Fatal("trigger.check changed the settings")
	}
}
