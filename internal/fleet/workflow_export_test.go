package fleet

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// exportFleet has a workflow "triage" run by reader and a notify stage, an
// agent it does not run, and triggers: two that start triage, one that
// starts an agent and one that starts another workflow.
func exportFleet(t *testing.T) FleetSettings {
	t.Helper()
	s := FleetSettings{
		Agents: []Agent{
			{Name: "idle", Command: "true", Backend: BackendDevcontainer},
			{Name: "reader", Command: "claude '${PROMPT}'", SystemPrompt: "Read it.\nThen sort it.", Backend: BackendDevcontainer},
		},
		Workflows: []Workflow{
			{Name: "triage", EntryStage: "read", Stages: map[string]WorkflowStage{
				"read": {Agent: "reader", Prompt: "Sort the mail.", Inputs: map[string]string{"event": "run.trigger_payload"}},
				"tell": {Notify: &WorkflowNotify{Message: "Sorted: {{read.summary}}"}, Inputs: map[string]string{"read": "stages.read.output"}},
			}},
			{Name: "other", EntryStage: "only", Stages: map[string]WorkflowStage{"only": {Agent: "idle", Inputs: map[string]string{"event": "run.trigger_payload"}}}},
		},
		Triggers: []Trigger{
			{Name: "nightly", Type: TriggerSchedule, Cron: "0 2 * * *", Prompt: "Sweep.", Workflow: "triage"},
			{Name: "queue", Type: TriggerBash, Cron: "*/5 * * * *", Script: "test -s queue", Workflow: "triage", Disabled: true},
			{Name: "direct", Type: TriggerSchedule, Cron: "0 3 * * *", AgentNames: []string{"reader"}},
			{Name: "elsewhere", Type: TriggerSchedule, Cron: "0 4 * * *", Workflow: "other"},
		},
	}
	norm, err := s.NormalizeAgents(s.Agents)
	if err != nil {
		t.Fatal(err)
	}
	s.Agents = norm
	if s.Triggers, err = NormalizeTriggers(s.Triggers, s.Agents, s.Workflows...); err != nil {
		t.Fatal(err)
	}
	return s
}

func exported(t *testing.T, s FleetSettings, name string) (WorkflowExport, []byte) {
	t.Helper()
	x, err := ExportWorkflow(s, name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.YAML()
	if err != nil {
		t.Fatal(err)
	}
	return x, data
}

// An export carries the workflow, the agents its stages run and the triggers
// that start it, and reads back as it was written.
func TestWorkflowExportRoundTrip(t *testing.T) {
	s := exportFleet(t)
	x, data := exported(t, s, "triage")
	if got := names(x.Agents, func(a Agent) string { return a.Name }); !slices.Equal(got, []string{"reader"}) {
		t.Errorf("agents %v, want the one its stages run", got)
	}
	if got := names(x.Triggers, func(t Trigger) string { return t.Name }); !slices.Equal(got, []string{"nightly", "queue"}) {
		t.Errorf("triggers %v, want those that start it", got)
	}
	text := string(data)
	for _, want := range []string{"kind: fleet-workflow", "version: 1", "system_prompt: |-", "entry_stage: read", "script: test -s queue", "disabled: true"} {
		if !strings.Contains(text, want) {
			t.Errorf("the file lacks %q:\n%s", want, text)
		}
	}
	for _, never := range []string{"agent_names", "agentNames", "workflow: triage"} {
		if strings.Contains(text, never) {
			t.Errorf("the file has %q, but its triggers start its workflow:\n%s", never, text)
		}
	}
	back, err := ParseWorkflowExport(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, x) {
		t.Errorf("read back\n%#v\nwrote\n%#v", back, x)
	}
}

func names[T any](in []T, name func(T) string) []string {
	out := []string{}
	for _, v := range in {
		out = append(out, name(v))
	}
	return out
}

// Into a fleet that has none of it, an import adds all of it; a bash
// trigger's script would run on the daemon's host, so it is added paused.
func TestWorkflowImportIntoAnEmptyFleet(t *testing.T) {
	x, _ := exported(t, exportFleet(t), "triage")
	x.Triggers[1].Disabled = false
	plan, err := PlanWorkflowImport(FleetSettings{}, x)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Taken || len(plan.Agents) != 1 || plan.Agents[0].Choice != (AgentChoice{Create: "reader"}) || !slices.Equal(plan.Agents[0].Stages, []string{"read"}) {
		t.Errorf("plan %+v", plan)
	}
	if plan.Triggers[0].Choice != (TriggerChoice{Add: true}) || plan.Triggers[1].Choice != (TriggerChoice{Add: true, Paused: true}) {
		t.Errorf("trigger choices %+v %+v", plan.Triggers[0].Choice, plan.Triggers[1].Choice)
	}
	s, res, err := ImportWorkflow(FleetSettings{}, x, WorkflowImport{})
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := FindWorkflow(s.Workflows, "triage"); !ok || w.Stages["read"].Agent != "reader" {
		t.Errorf("workflows %+v", s.Workflows)
	}
	if a, _ := FindAgent(s.Agents, "reader"); a.SystemPrompt != "Read it.\nThen sort it." {
		t.Errorf("agents %+v", s.Agents)
	}
	if q, _ := FindTrigger(s.Triggers, "queue"); q.Workflow != "triage" || !q.Disabled {
		t.Errorf("queue %+v", q)
	}
	want := []string{"workflow triage: added", "agent reader: added", "trigger nightly: added", "trigger queue: added, paused"}
	if got := res.Lines(); !slices.Equal(got, want) {
		t.Errorf("result %q, want %q", got, want)
	}
}

// Imported again, over itself, the workflow is replaced and nothing else is
// added: its agent and its triggers are the fleet's already.
func TestWorkflowReimportAddsNothing(t *testing.T) {
	s := exportFleet(t)
	x, _ := exported(t, s, "triage")
	if _, _, err := ImportWorkflow(s, x, WorkflowImport{}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("imported over a stored workflow without replacing it: %v", err)
	}
	plan, err := PlanWorkflowImport(s, x)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Taken || plan.Agents[0].Same != "reader" || plan.Agents[0].Choice != (AgentChoice{Use: "reader"}) {
		t.Errorf("agent plan %+v", plan.Agents[0])
	}
	for _, ti := range plan.Triggers {
		if ti.Same != ti.Trigger.Name || ti.Taken || ti.Choice.Add {
			t.Errorf("trigger plan %+v", ti)
		}
	}
	// Asked to add them anyway, it adds none: each starts it already.
	again, res, err := ImportWorkflow(s, x, WorkflowImport{Replace: true, Triggers: map[string]TriggerChoice{"nightly": {Add: true, Name: "nightly-2"}, "queue": {Add: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, s) {
		t.Errorf("changed the fleet:\n%+v\nwas\n%+v", again, s)
	}
	want := []string{"workflow triage: replaced", "agent reader: runs as the fleet's reader", "trigger nightly: not added, the fleet's nightly starts it already", "trigger queue: not added, the fleet's queue starts it already"}
	if got := res.Lines(); !slices.Equal(got, want) {
		t.Errorf("result %q, want %q", got, want)
	}
}

// Under another name, its triggers are the fleet's already, but start the
// first copy: they are not added unless asked for, under a free name.
func TestWorkflowImportUnderAnotherName(t *testing.T) {
	s := exportFleet(t)
	x, _ := exported(t, s, "triage")
	got, res, err := ImportWorkflow(s, x, WorkflowImport{Name: "triage-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) != len(s.Agents) || len(got.Triggers) != len(s.Triggers) {
		t.Errorf("added agents or triggers: %+v %+v", got.Agents, got.Triggers)
	}
	want := []string{"workflow triage-2: added", "agent reader: runs as the fleet's reader", "trigger nightly: not added, the fleet's nightly is the same", "trigger queue: not added, the fleet's queue is the same"}
	if got := res.Lines(); !slices.Equal(got, want) {
		t.Errorf("result %q, want %q", got, want)
	}
	if _, _, err := ImportWorkflow(s, x, WorkflowImport{Name: "triage-2", Triggers: map[string]TriggerChoice{"nightly": {Add: true}}}); err == nil || !strings.Contains(err.Error(), `trigger "nightly" already exists`) {
		t.Errorf("added a trigger of a taken name: %v", err)
	}
	got, _, err = ImportWorkflow(s, x, WorkflowImport{Name: "triage-2", Triggers: map[string]TriggerChoice{"nightly": {Add: true, Name: "nightly-2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := FindTrigger(got.Triggers, "nightly-2"); n.Workflow != "triage-2" || n.Cron != "0 2 * * *" {
		t.Errorf("nightly-2 %+v", n)
	}
}

// An agent of the fleet runs the stages of the file's when it is the same,
// whatever its name, or has its name; the user may add the file's instead,
// under a free name, or choose another of the fleet's.
func TestWorkflowImportAgents(t *testing.T) {
	src := exportFleet(t)
	x, _ := exported(t, src, "triage")

	same := FleetSettings{Agents: []Agent{{Name: "mine", Command: "claude '${PROMPT}'", SystemPrompt: "Read it.\nThen sort it.", Backend: BackendDevcontainer}}}
	plan, err := PlanWorkflowImport(same, x)
	if err != nil {
		t.Fatal(err)
	}
	if a := plan.Agents[0]; a.Same != "mine" || a.Named || a.Choice != (AgentChoice{Use: "mine"}) {
		t.Errorf("the same agent under another name: %+v", a)
	}
	s, _, err := ImportWorkflow(same, x, WorkflowImport{})
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := FindWorkflow(s.Workflows, "triage"); w.Stages["read"].Agent != "mine" || len(s.Agents) != 1 {
		t.Errorf("stages %+v, agents %+v", w.Stages, s.Agents)
	}

	other := FleetSettings{Agents: []Agent{{Name: "reader", Command: "claude '${PROMPT}'", Backend: BackendDevcontainer}, {Name: "helper", Command: "true", Backend: BackendDevcontainer}}}
	plan, err = PlanWorkflowImport(other, x)
	if err != nil {
		t.Fatal(err)
	}
	if a := plan.Agents[0]; a.Same != "" || !a.Named || !slices.Equal(a.Differs, []string{"system prompt"}) || a.Choice != (AgentChoice{Use: "reader"}) {
		t.Errorf("another agent of its name: %+v", a)
	}
	_, res, err := ImportWorkflow(other, x, WorkflowImport{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Lines()[1]; got != "agent reader: runs as the fleet's reader, whose system prompt differs" {
		t.Errorf("result %q", got)
	}
	if _, _, err := ImportWorkflow(other, x, WorkflowImport{Agents: map[string]AgentChoice{"reader": {Create: "reader"}}}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("added an agent of a taken name: %v", err)
	}
	s, res, err = ImportWorkflow(other, x, WorkflowImport{Agents: map[string]AgentChoice{"reader": {Create: "reader-2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := FindWorkflow(s.Workflows, "triage"); w.Stages["read"].Agent != "reader-2" {
		t.Errorf("stages %+v", w.Stages)
	}
	if a, _ := FindAgent(s.Agents, "reader-2"); a.SystemPrompt != "Read it.\nThen sort it." || !res.Agents[0].Added {
		t.Errorf("reader-2 %+v, result %+v", a, res.Agents)
	}
	s, _, err = ImportWorkflow(other, x, WorkflowImport{Agents: map[string]AgentChoice{"reader": {Use: "helper"}}})
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := FindWorkflow(s.Workflows, "triage"); w.Stages["read"].Agent != "helper" || len(s.Agents) != 2 {
		t.Errorf("stages %+v, agents %+v", w.Stages, s.Agents)
	}
	for _, c := range []WorkflowImport{
		{Agents: map[string]AgentChoice{"reader": {Use: "gone"}}},
		{Agents: map[string]AgentChoice{"reader": {Use: "helper", Create: "x"}}},
		{Agents: map[string]AgentChoice{"writer": {Use: "helper"}}},
		{Triggers: map[string]TriggerChoice{"hourly": {Add: true}}},
	} {
		if _, _, err := ImportWorkflow(other, x, c); err == nil {
			t.Errorf("took %+v", c)
		}
	}
}

// A bare workflow's YAML imports too: the fleet's agents run its stages.
func TestWorkflowImportOfABareWorkflow(t *testing.T) {
	x, err := ParseWorkflowExport([]byte("name: bare\nentry_stage: one\nstages:\n  one:\n    agent: worker\n    inputs: {event: run.trigger_payload}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Agents) != 0 || len(x.Triggers) != 0 || x.Workflow.Name != "bare" {
		t.Errorf("read %+v", x)
	}
	plan, err := PlanWorkflowImport(FleetSettings{}, x)
	if err != nil {
		t.Fatal(err)
	}
	if a := plan.Agents[0]; a.Agent != nil || a.Choice != (AgentChoice{}) {
		t.Errorf("an agent neither the file nor the fleet has: %+v", a)
	}
	if _, _, err := ImportWorkflow(FleetSettings{}, x, WorkflowImport{}); err == nil || !strings.Contains(err.Error(), "does not define agent") {
		t.Errorf("imported without an agent: %v", err)
	}
	if _, _, err := ImportWorkflow(FleetSettings{}, x, WorkflowImport{Agents: map[string]AgentChoice{"worker": {Create: "worker"}}}); err == nil {
		t.Error("added an agent the file does not define")
	}
	mine := FleetSettings{Agents: []Agent{{Name: "worker", Command: "true", Backend: BackendDevcontainer}}}
	if _, _, err := ImportWorkflow(mine, x, WorkflowImport{}); err != nil {
		t.Error(err)
	}
}

// What no fleet could import is refused as it is read.
func TestWorkflowExportRefused(t *testing.T) {
	_, data := exported(t, exportFleet(t), "triage")
	if _, err := ParseWorkflow(data); err == nil || !strings.Contains(err.Error(), "fleet workflow import") {
		t.Errorf("an export read as a bare workflow: %v", err)
	}
	good := string(data)
	for _, tc := range [][2]string{
		{"version: 1", "version: 2"},
		{"kind: fleet-workflow", "kind: something-else"},
		{"agent: reader", "agent: reader\n      depends_on: x"},
		{"cron: '*/5 * * * *'", "cron: 'every five minutes'"},
		{"- name: nightly", "- name: queue"},
		{"  - name: reader", "  - name: reader\n    backend: mainframe"},
		{"  - name: reader", "  - name: reader\n    agent_names: [x]"},
		{"entry_stage: read", "entry_stage: missing"},
	} {
		bad := strings.Replace(good, tc[0], tc[1], 1)
		if bad == good {
			t.Fatalf("%q is not in\n%s", tc[0], good)
		}
		if _, err := ParseWorkflowExport([]byte(bad)); err == nil {
			t.Errorf("read with %q", tc[1])
		}
	}
	if _, err := ParseWorkflowExport([]byte(strings.Repeat("#", MaxWorkflowExportBytes+1))); err == nil {
		t.Error("read a file that is too large")
	}
}

// An export names the workflow a stage starts but does not carry it: a fleet
// without that workflow refuses the import, naming it.
func TestWorkflowImportOfAStartStage(t *testing.T) {
	src := startFleet(startFlow("plan", "implement"), plainFlow("implement"))
	_, data := exported(t, src, "plan")
	x, err := ParseWorkflowExport(data)
	if err != nil {
		t.Fatal(err)
	}
	if plan, err := PlanWorkflowImport(startFleet(), x); err != nil || len(plan.Agents) != 1 || plan.Agents[0].Name != "worker" {
		t.Errorf("plan %+v: %v, want only the agent stage's agent", plan.Agents, err)
	}
	if _, _, err := ImportWorkflow(startFleet(), x, WorkflowImport{}); err == nil || !strings.Contains(err.Error(), `"implement"`) {
		t.Errorf("imported without the workflow it starts: %v", err)
	}
	s, _, err := ImportWorkflow(startFleet(plainFlow("implement")), x, WorkflowImport{})
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := FindWorkflow(s.Workflows, "plan"); w.Stages["start"].Start == nil || w.Stages["start"].Start.Workflow != "implement" || w.Stages["start"].Agent != "" {
		t.Errorf("imported %+v", w.Stages["start"])
	}
}

// One that starts itself still does when it is imported under another name.
func TestWorkflowImportThatStartsItselfRenamed(t *testing.T) {
	src := startFleet(startFlow("loop", "loop"))
	x, _ := exported(t, src, "loop")
	for name, into := range map[string]FleetSettings{"an empty fleet": startFleet(), "the fleet it is from": src} {
		s, _, err := ImportWorkflow(into, x, WorkflowImport{Name: "loop-2"})
		if err != nil {
			t.Errorf("into %s: %v", name, err)
			continue
		}
		if w, _ := FindWorkflow(s.Workflows, "loop-2"); w.Stages["start"].Start.Workflow != "loop-2" {
			t.Errorf("into %s: loop-2 starts %q", name, w.Stages["start"].Start.Workflow)
		}
	}
	if x.Workflow.Stages["start"].Start.Workflow != "loop" {
		t.Error("the import changed the export")
	}
}
