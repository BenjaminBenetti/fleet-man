package tui

import (
	"image"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func (d *editorDriver) view() string { return ansi.Strip(d.m.View()) }

func (d *editorDriver) enter() {
	d.t.Helper()
	d.send(tea.KeyMsg{Type: tea.KeyEnter})
}

func (d *editorDriver) choices() []string { return d.e.fields[len(d.e.values)].choices }

func (d *editorDriver) pick(value string) {
	d.t.Helper()
	i := slices.Index(d.choices(), value)
	if d.e.op == "" || i < 0 {
		d.t.Fatalf("op %q has no choice %q in %v: %s", d.e.op, value, d.choices(), d.e.message)
	}
	d.e.choice = i
	d.enter()
}

func (d *editorDriver) shows(wants ...string) {
	d.t.Helper()
	view := d.view()
	for _, want := range wants {
		if !strings.Contains(view, want) {
			d.t.Fatalf("missing %q in\n%s", want, view)
		}
	}
}

// startEditor is testWorkflowEditor with a workflow "Implement" to start.
func startEditor(t *testing.T) *editorDriver {
	d := testWorkflowEditor(t, 118)
	f := d.m.st.Fleets["alpha"]
	f.Settings.Workflows = append(f.Settings.Workflows, fleet.Workflow{Name: "Implement", EntryStage: "write", Stages: map[string]fleet.WorkflowStage{"write": {Agent: "writer"}}})
	return d
}

// A start stage is added beside the agents, asks which workflow it starts, and
// can be given another one later.
func TestWorkflowStartStageInTheEditor(t *testing.T) {
	d := startEditor(t)
	d.key("a")
	if got := d.choices(); !reflect.DeepEqual(got, []string{"writer", "reviewer", notifyChoice, startChoice}) {
		t.Fatalf("add offers %v", got)
	}
	d.pick(startChoice)
	if got := d.choices(); !reflect.DeepEqual(got, []string{"Review", "Implement"}) {
		t.Fatalf("workflows to start %v", got)
	}
	d.pick("Implement")
	if d.e.input.Placeholder != "start" {
		t.Fatalf("suggested ID %q", d.e.input.Placeholder)
	}
	d.e.input.SetValue("not an id")
	d.enter()
	if d.e.op == "" || !strings.Contains(d.e.message, "for the stage ID") {
		t.Fatalf("a bad ID: op %q, %s", d.e.op, d.e.message)
	}
	d.e.input.SetValue("")
	d.enter()
	s, ok := d.e.draft.Stages["start"]
	if !ok || s.Start == nil || s.Start.Workflow != "Implement" || s.Agent != "" || s.Notify != nil || d.e.selected != "start" || !d.e.dirty {
		t.Fatalf("added %+v, selected %s", s, d.e.selected)
	}
	d.shows("▶ start", "→ Implement ─", "start  ·  ▶ start a workflow", "Starts: Implement", "m workflow")

	d.key("m")
	if d.e.op != "target" || d.choices()[d.e.choice] != "Implement" {
		t.Fatalf("m: op %q, choice %d of %v", d.e.op, d.e.choice, d.choices())
	}
	d.pick("Review")
	if got := d.e.draft.Stages["start"].Start.Workflow; got != "Review" {
		t.Fatalf("starts %q", got)
	}
	d.shows("Starts: Review")

	// The mouse gets there through the stage's actions, which leave out what a
	// start stage does not have.
	d.click(d.at("[Stage actions]", ""))
	for _, no := range []string{"Change agent", "Receive a previous round’s result", "Go back every time"} {
		if slices.Contains(d.choices(), no) {
			t.Fatalf("a start stage's actions offer %q", no)
		}
	}
	d.pick("Change the workflow it starts")
	d.pick("Implement")
	if got := d.e.draft.Stages["start"].Start.Workflow; got != "Implement" {
		t.Fatalf("starts %q", got)
	}

	d.e.selected = "write"
	d.key("c")
	d.pick("start")
	d.e.input.SetValue("plan")
	d.enter()
	d.e.selected = "review"
	d.key("i")
	d.enter()
	set, err := fleet.UpsertWorkflow(d.m.st.Fleets["alpha"].Settings, d.e.draft)
	if err != nil || set.Workflows[0].Stages["start"].Inputs["plan"] != "stages.write.output" {
		t.Fatalf("saving it: %v", err)
	}
}

func TestWorkflowStartStageRefusesWhatItCannotTake(t *testing.T) {
	d := startEditor(t)
	start := fleet.WorkflowStage{Start: &fleet.WorkflowStart{Workflow: "Implement"}, Inputs: map[string]string{"plan": "stages.write.output"}}
	d.e.draft.Stages["go"] = start
	d.e.selected = "go"
	for k, want := range map[string]string{"g": "no agent", "D": "nothing decides", "r": "nothing decides", "f": "nothing decides", "b": "takes no feedback", "B": "no way back"} {
		d.e.message = ""
		d.key(k)
		if d.e.op != "" || !strings.Contains(d.e.message, "go starts a workflow") || !strings.Contains(d.e.message, want) {
			t.Fatalf("%s on a start stage: op %q, %s", k, d.e.op, d.e.message)
		}
	}
	if !reflect.DeepEqual(d.e.draft.Stages["go"], start) || len(d.e.draft.Decisions) != 0 {
		t.Fatalf("changed to %+v", d.e.draft.Stages["go"])
	}
}

// Going back to a stage without an agent gives it no feedback, which it could
// not take.
func TestWorkflowReturnsToAgentlessStagesWithoutFeedback(t *testing.T) {
	for name, s := range map[string]fleet.WorkflowStage{
		"start":  {Start: &fleet.WorkflowStart{Workflow: "Implement"}},
		"notify": {Notify: &fleet.WorkflowNotify{}},
	} {
		for _, op := range []string{"B", "D"} {
			t.Run(name+" "+op, func(t *testing.T) {
				d := startEditor(t)
				s.Inputs = map[string]string{"event": "run.trigger_payload"}
				d.e.draft.Stages["first"] = s
				d.e.draft.Stages["review"] = fleet.WorkflowStage{Agent: "reviewer", Inputs: map[string]string{"first": "stages.first.output"}}
				d.e.selected = "review"
				d.key(op)
				if op == "D" {
					d.pick(reviewRule)
				}
				d.pick("first")
				d.enter()
				if op == "B" {
					d.enter()
				}
				if got := d.e.draft.Stages["first"].ReturnInputs; len(got) != 0 || !d.e.draft.ReturnsTo("first") {
					t.Fatalf("feedback %v, returns %v", got, d.e.draft.ReturnsTo("first"))
				}
				if err := d.e.draft.Validate(d.m.st.Fleets["alpha"].Settings.Agents); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Agents may have any name, also that of the choices beside them.
func TestWorkflowAddFormTellsAgentsFromItsOwnChoices(t *testing.T) {
	names := []string{startChoice, notifyChoice, "▶ start a workflow", "✉ notify"}
	for i, name := range names {
		d := startEditor(t)
		f := d.m.st.Fleets["alpha"]
		f.Settings.Agents = nil
		for _, n := range names {
			f.Settings.Agents = append(f.Settings.Agents, fleet.Agent{Name: n})
		}
		d.key("a")
		got := d.choices()
		if len(got) != len(names)+2 || slices.Index(got, notifyChoice) != len(names) || slices.Index(got, startChoice) != len(names)+1 {
			t.Fatalf("agents look like the other choices: %q", got)
		}
		d.e.choice = i
		d.enter()
		d.e.input.SetValue("it")
		d.enter()
		if s := d.e.draft.Stages["it"]; s.Agent != name || s.Agentless() {
			t.Fatalf("picked agent %q, added %+v", name, s)
		}
		if view := d.view(); strings.Contains(view, "it  ·  ▶") || strings.Contains(view, "it  ·  ✉") {
			t.Fatalf("agent %q looks like a stage without one\n%s", name, view)
		}
	}
}

// A new workflow can start itself before it is saved, and still does under
// another name.
func TestNewWorkflowStartsItself(t *testing.T) {
	d := startEditor(t)
	d.m.fleetPage.openWorkflowEditor(&d.m, "alpha", -1)
	d.e.input.SetValue("Loop")
	d.enter()
	d.key("a")
	d.pick(startChoice)
	if got := d.choices(); !reflect.DeepEqual(got, []string{"Review", "Implement", "Loop"}) {
		t.Fatalf("workflows to start %v", got)
	}
	d.pick("Loop")
	d.enter()
	d.key("a")
	d.pick(startChoice)
	d.pick("Implement")
	d.enter()
	if d.e.draft.EntryStage != "start" || d.e.draft.Stages["start"].Inputs["event"] != "run.trigger_payload" {
		t.Fatalf("as the entry stage: %+v", d.e.draft)
	}
	d.key("n")
	d.e.input.SetValue("Again")
	d.enter()
	a, b := d.e.draft.Stages["start"].Start.Workflow, d.e.draft.Stages["start_2"].Start.Workflow
	if a != "Again" || b != "Implement" {
		t.Fatalf("after the rename they start %q and %q", a, b)
	}
	if strings.Contains(d.view(), "missing") {
		t.Fatalf("its own name is missing\n%s", d.view())
	}
}

// A new workflow cannot take the name of one the fleet has: its stages that
// start itself would start that one after a rename.
func TestNewWorkflowRefusesATakenName(t *testing.T) {
	d := startEditor(t)
	d.m.fleetPage.openWorkflowEditor(&d.m, "alpha", -1)
	name := func(name string) {
		t.Helper()
		d.e.input.SetValue(name)
		d.enter()
	}
	name("Implement")
	if d.e.op != "name" || d.e.draft.Name != "" {
		t.Fatalf("took the name: op %q, draft %q", d.e.op, d.e.draft.Name)
	}
	d.shows(`the fleet already has a workflow "Implement"`)
	name("Loop")
	d.key("a")
	d.pick(startChoice)
	d.pick("Loop")
	d.enter()
	d.key("n")
	name("Implement")
	if d.e.op != "name" || d.e.draft.Name != "Loop" || d.e.draft.Stages["start"].Start.Workflow != "Loop" {
		t.Fatalf("renamed: op %q, draft %+v", d.e.op, d.e.draft)
	}
	// Its name is taken by a workflow saved meanwhile.
	f := d.m.st.Fleets["alpha"]
	f.Settings.Workflows = append(f.Settings.Workflows, fleet.Workflow{Name: "Loop"})
	name("Again")
	if d.e.op != "" || d.e.draft.Name != "Again" || d.e.draft.Stages["start"].Start.Workflow != "Again" {
		t.Fatalf("after the rename: op %q, draft %+v", d.e.op, d.e.draft)
	}
}

func TestWorkflowStartStageWithAMissingTarget(t *testing.T) {
	d := startEditor(t)
	d.e.draft.Stages["go"] = fleet.WorkflowStage{Start: &fleet.WorkflowStart{Workflow: "Gone"}, Inputs: map[string]string{"plan": "stages.write.output"}}
	d.e.draft.Stages["review"] = fleet.WorkflowStage{Agent: "reviewer", Inputs: map[string]string{"plan": "stages.write.output"}}
	d.e.selected = "go"
	d.shows("✗ Gone ─", "Starts: Gone ", "missing: the fleet has no such workflow")
	d.m.width = 34
	var words []string
	for _, line := range strings.Split(d.view(), "\n") {
		words = append(words, strings.Fields(strings.Trim(line, "│ "))...)
	}
	if text := strings.Join(words, " "); !strings.Contains(text, "Starts: Gone missing: the fleet has no such workflow") {
		t.Fatalf("cut in a narrow panel\n%s", d.view())
	}
	d.m.width = 118
	d.key("s")
	if !strings.Contains(d.e.message, `starts workflow "Gone", which the fleet does not have`) {
		t.Fatalf("saved: %s", d.e.message)
	}
	d.key("m")
	d.shows("It starts Gone now, which the fleet does not have.")
	if slices.Contains(d.choices(), "Gone") {
		t.Fatalf("offers %v", d.choices())
	}
	d.pick("Implement")
	if view := d.view(); strings.Contains(view, "missing") || strings.Contains(view, "✗") {
		t.Fatalf("still missing\n%s", view)
	}
}

// A long or wide name keeps its node's border, and what is below it, in place.
func TestWorkflowStartStageNodeKeepsItsShape(t *testing.T) {
	for _, name := range []string{"a-workflow-with-a-very-long-name-indeed", "計画を実装するワークフローです", "two\nlines"} {
		d := startEditor(t)
		f := d.m.st.Fleets["alpha"]
		f.Settings.Workflows = append(f.Settings.Workflows, fleet.Workflow{Name: name})
		d.e.draft.Stages["go"] = fleet.WorkflowStage{Start: &fleet.WorkflowStart{Workflow: name}, Inputs: map[string]string{"plan": "stages.write.output"}}
		panel := &workflowPanel{width: 70, height: 20, origin: image.Point{}}
		d.e.drawGraph(panel, 20, f.Settings.Workflows)
		if len(panel.lines) != 9 {
			t.Fatalf("%d lines", len(panel.lines))
		}
		top, bottom := ansi.Strip(panel.lines[5]), ansi.Strip(panel.lines[7])
		cell := func(line, s string) int { return ansi.StringWidth(line[:strings.Index(line, s)]) }
		if !strings.Contains(bottom, "→ ") || cell(top, "╭") != cell(bottom, "╰") || cell(top, "╮") != cell(bottom, "╯") {
			t.Fatalf("%q:\n%s\n%s", name, top, bottom)
		}
	}
}

func TestWorkflowRunLinesShowStartedRuns(t *testing.T) {
	const definition = `"definition":{"stages":{"go":{"start":{"workflow":"Implement"}},"write":{"agent":"writer"}}}`
	for name, tc := range map[string]struct {
		run      string
		want, no []string
	}{
		"finished": {
			`{"status":"succeeded","round":1,` + definition + `,"visits":[{"stage":"go","instance":"","status":"succeeded","round":1,"output":{"workflow":"Implement","run_id":"c0ffee"}}]}`,
			[]string{"Round 1   go   succeeded\n  ▶ started workflow Implement   run c0ffee"},
			[]string{"notify stage", "Started by", `"run_id"`},
		},
		"pending": {
			`{"status":"running","round":2,` + definition + `,"visits":[{"stage":"go","instance":"","status":"pending","round":2}]}`,
			[]string{"Round 2   go   pending\n  ▶ start stage for workflow Implement"},
			[]string{"notify stage", "started"},
		},
		"failed": {
			`{"status":"failed","failure":"stage go: no","round":1,` + definition + `,"visits":[{"stage":"go","instance":"","status":"failed","round":1,"error":"start workflow \"Implement\": no"}]}`,
			[]string{"  ▶ start stage for workflow Implement\n  start workflow \"Implement\": no"},
			[]string{"notify stage", "started"},
		},
		"child": {
			`{"status":"running","round":1,"depth":2,"started_by":{"run_id":"beef","workflow":"Plan","stage":"go","round":3},"visits":[]}`,
			[]string{"running   ·   round 1\nStarted by workflow Plan   run beef   stage go (round 3)"},
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			lines, problem := workflowRunLines([]byte(tc.run))
			text := strings.Join(lines, "\n")
			if problem != "" {
				t.Fatal(problem)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in\n%s", want, text)
				}
			}
			for _, no := range tc.no {
				if strings.Contains(text, no) {
					t.Errorf("%q in\n%s", no, text)
				}
			}
		})
	}
}

// A start stage may wait for the run it starts, also when it starts another
// workflow instead.
func TestWorkflowStartStageWaitsInTheEditor(t *testing.T) {
	d := startEditor(t)
	d.e.draft.Stages["go"] = fleet.WorkflowStage{Start: &fleet.WorkflowStart{Workflow: "Implement"}, Inputs: map[string]string{"plan": "stages.write.output"}}
	d.e.selected = "go"
	d.shows("Does not wait for that run")
	d.key("W")
	if !d.e.draft.Stages["go"].Start.Wait || !d.e.dirty {
		t.Fatalf("not waiting: %s", d.e.message)
	}
	d.shows("Waits until that run has ended", "⇄ Implement")
	d.key("m")
	d.pick("Review")
	if s := d.e.draft.Stages["go"].Start; s.Workflow != "Review" || !s.Wait {
		t.Fatalf("after another workflow %+v", s)
	}
	d.e.draft.Decisions = map[string]fleet.WorkflowDecision{"ended": {From: "go", Field: "status", Cases: map[string]fleet.WorkflowCase{"failed": {Finish: "failed"}}}}
	d.key("W")
	if !d.e.draft.Stages["go"].Start.Wait || !strings.Contains(d.e.message, "Decision ended") {
		t.Fatalf("a decision reads it: %s", d.e.message)
	}
	d.e.draft.Decisions = nil
	d.key("W")
	if d.e.draft.Stages["go"].Start.Wait {
		t.Fatal("still waiting")
	}
}

func TestWorkflowReturnsInTheEditor(t *testing.T) {
	d := startEditor(t)
	d.shows("Returns: last stage")
	d.key("R")
	d.e.input.SetValue("draft")
	d.enter()
	d.pick("the result of write")
	if got := d.e.draft.Returns; !reflect.DeepEqual(got, map[string]string{"draft": "stages.write.output"}) || !d.e.dirty {
		t.Fatalf("returns %v: %s", got, d.e.message)
	}
	d.shows("Returns: 1")
	d.key("R")
	d.shows("draft ← write")
	d.e.input.SetValue("draft")
	d.enter()
	d.pick(returnNothing)
	if len(d.e.draft.Returns) != 0 {
		t.Fatalf("returns %v", d.e.draft.Returns)
	}
}

func TestWorkflowHistoryOfAWait(t *testing.T) {
	text := func(visit string) string {
		lines, problem := workflowRunLines([]byte(`{"status":"running","definition":{"stages":{"go":{"start":{"workflow":"ship","wait":true}}}},"visits":[` + visit + `]}`))
		if problem != "" {
			t.Fatal(problem)
		}
		return strings.Join(lines, "\n")
	}
	if got := text(`{"stage":"go","status":"running","started_run":"abc"}`); !strings.Contains(got, "run abc   waiting for it to end") {
		t.Fatal(got)
	}
	got := text(`{"stage":"go","status":"succeeded","started_run":"abc","output":{"workflow":"ship","run_id":"abc","status":"failed","failure":"stage x","result":{"n":1}}}`)
	if !strings.Contains(got, "run abc   failed") || !strings.Contains(got, `stage x {"n":1}`) {
		t.Fatal(got)
	}
}
