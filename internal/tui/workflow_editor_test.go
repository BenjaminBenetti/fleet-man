package tui

import (
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type editorDriver struct {
	t *testing.T
	m model
	e *workflowEditor
}

func testWorkflowEditor(t *testing.T, width int) *editorDriver {
	t.Helper()
	m, page := newAutomationModel(t)
	m.currentPage, m.width, m.height = page, width, 34
	f := m.st.Fleets["alpha"]
	f.Settings.Agents = []fleet.Agent{{Name: "writer"}, {Name: "reviewer"}}
	f.Settings.Workflows = []fleet.Workflow{{Name: "Review", EntryStage: "write", Stages: map[string]fleet.WorkflowStage{
		"write":  {Agent: "writer", Inputs: map[string]string{"event": "run.trigger_payload"}},
		"review": {Agent: "reviewer"},
	}}}
	page.openWorkflowEditor(m, "alpha", 0)
	return &editorDriver{t, *m, &page.workflowEditor}
}

// Locate real screen cells independently of the hit map. This catches drift
// between a painted port/button and the destination the mouse handler sees.
func (d *editorDriver) at(label, next string) image.Point {
	d.t.Helper()
	view := ansi.Strip(d.m.View())
	for y, line := range strings.Split(view, "\n") {
		start := strings.Index(line, label)
		if start < 0 {
			continue
		}
		if next != "" {
			i := strings.Index(line[start+len(label):], next)
			if i < 0 {
				continue
			}
			start += len(label) + i
		}
		return image.Pt(ansi.StringWidth(line[:start])+1, y)
	}
	d.t.Fatalf("missing %q %q in editor\n%s", label, next, view)
	return image.Point{}
}

func (d *editorDriver) send(msg tea.Msg) {
	d.t.Helper()
	m, _ := d.m.Update(msg)
	d.m = m.(model)
	d.m.View()
}
func (d *editorDriver) mouse(action tea.MouseAction, button tea.MouseButton, point image.Point) {
	d.send(tea.MouseMsg{Action: action, Button: button, X: point.X, Y: point.Y})
}
func (d *editorDriver) click(point image.Point) {
	d.mouse(tea.MouseActionPress, tea.MouseButtonLeft, point)
	d.mouse(tea.MouseActionRelease, tea.MouseButtonLeft, point)
}
func (d *editorDriver) key(k string) { d.send(workflowKey(k)) }

func TestWorkflowMouseConnectAndRename(t *testing.T) {
	for _, tc := range []struct {
		name  string
		width int
		drag  bool
	}{
		{"click in split pane", 118, false}, {"drag in compact pane", 70, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testWorkflowEditor(t, tc.width)
			s := d.e.draft.Stages["review"]
			s.Inputs = map[string]string{"write": "run.trigger_payload"}
			s.ReturnInputs = map[string]string{"write_2": "previous.write.output"}
			d.e.draft.Stages["review"] = s
			from, to := d.at("write", "[+]"), d.at("review", "")
			d.mouse(tea.MouseActionPress, tea.MouseButtonLeft, from)
			if tc.drag {
				d.mouse(tea.MouseActionMotion, tea.MouseButtonLeft, to)
				if d.e.wireHover != "review" {
					t.Fatal("drag missed destination")
				}
				d.mouse(tea.MouseActionRelease, tea.MouseButtonLeft, to)
			} else {
				d.mouse(tea.MouseActionRelease, tea.MouseButtonLeft, from)
				d.click(to)
			}
			inputs := d.e.draft.Stages["review"].Inputs
			if inputs["write_3"] != "stages.write.output" || inputs["write"] != "run.trigger_payload" || d.e.selected != "review" {
				t.Fatal(inputs, d.e.selected)
			}
			if !strings.Contains(ansi.Strip(d.m.View()), "review reads this result") {
				t.Fatal("missing connection feedback")
			}
			d.click(d.at("write_3 ←", ""))
			d.mouse(tea.MouseActionPress, tea.MouseButtonWheelDown, d.at("[OK]", ""))
			if d.e.input.Value() != "write_3" {
				t.Fatal("scroll modified the input field")
			}
			d.e.input.SetValue("submission")
			d.click(d.at("[OK]", ""))
			if inputs["submission"] != "stages.write.output" || len(inputs) != 2 {
				t.Fatal(inputs)
			}
			d.click(d.at("write", "[+]"))
			d.click(d.at("review", ""))
			if len(inputs) != 2 {
				t.Fatal("reconnecting made a second binding")
			}
			d.click(d.at("review", "[+]"))
			d.click(d.at("write", ""))
			if d.e.wireFrom != "review" || len(d.e.draft.Stages["write"].Inputs) != 1 {
				t.Fatal("cycle accepted")
			}
			d.click(d.at("[Cancel link]", ""))
			if d.e.wireFrom != "" || d.m.fleetPage.mode != viewWorkflow {
				t.Fatal("cancelled the editor instead of the wire")
			}
		})
	}
}

func TestWorkflowDecisionFromCanvas(t *testing.T) {
	d := testWorkflowEditor(t, 96)
	d.key("c")
	d.click(d.at("› review", ""))
	if d.e.input.Placeholder != "write" {
		t.Fatal(d.e.input.Placeholder)
	}
	d.key("enter")
	d.click(d.at("review", "[+]"))
	d.key("esc")
	d.click(d.at("review", ""))
	d.click(d.at("[Decision]", ""))
	d.click(d.at("Approve or request changes", ""))
	d.click(d.at("› write", ""))
	d.click(d.at("[Cancel]", ""))
	if len(d.e.draft.Stages["review"].Routes) != 0 || len(d.e.draft.Stages["write"].ReturnInputs) != 0 {
		t.Fatal("partial decision escaped cancelled form")
	}
	d.click(d.at("[Decision]", ""))
	d.click(d.at("Approve or request changes", ""))
	d.click(d.at("› write", ""))
	d.click(d.at("[OK]", ""))
	s := d.e.draft.Stages["review"]
	if s.SwitchOn != "output.decision" || s.Routes["approve"].Finish != "succeeded" || s.Routes["reject"] != (fleet.WorkflowRoute{ReturnTo: "write", MaxReturns: 2, OnLimit: "needs_attention"}) {
		t.Fatal(s)
	}
	if d.e.draft.Stages["write"].ReturnInputs["review"] != "previous.review.output" {
		t.Fatal("rejection feedback missing")
	}
	if err := d.e.draft.Validate(d.m.st.Fleets["alpha"].Settings.Agents); err != nil {
		t.Fatal(err)
	}
	d.click(d.at("[Decision]", ""))
	if strings.Contains(ansi.Strip(d.m.View()), "Approve or request changes") {
		t.Fatal("preset could replace existing routes")
	}
	d.click(d.at("Finish on a value", ""))
	d.click(d.at("[OK]", ""))
	d.e.input.SetValue("escalate")
	d.click(d.at("[OK]", ""))
	d.click(d.at("needs_attention", ""))
	if d.e.draft.Stages["review"].Routes["escalate"].Finish != "needs_attention" {
		t.Fatal("custom route missing")
	}
	if !reflect.DeepEqual(d.m.st.Fleets["alpha"].Settings.Workflows[0].Stages["review"], fleet.WorkflowStage{Agent: "reviewer"}) {
		t.Fatal("editor modified saved definition before Save")
	}
}

func TestWorkflowListClickWhenTerminalClipsTopRows(t *testing.T) {
	mp, page := newAutomationModel(t)
	mp.width, mp.height = 96, 14
	mp.currentPage = page
	f := mp.st.Fleets["alpha"]
	for _, name := range []string{"First", "Second", "Third", "Fourth", "Fifth", "Sixth"} {
		f.Settings.Workflows = append(f.Settings.Workflows, fleet.Workflow{Name: name, EntryStage: "hello", Stages: map[string]fleet.WorkflowStage{"hello": {Agent: "hello"}}})
	}
	page.toggleAutomationMode(mp, "alpha")
	screen := strings.Split(ansi.Strip(mp.View()), "\n")
	if len(screen) <= mp.height {
		t.Fatal("expected clipped fleet list")
	}
	for y, line := range screen[len(screen)-mp.height:] {
		if strings.Contains(line, "Sixth") {
			mp.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 17, Y: y})
			if page.mode != viewWorkflow || page.workflowEditor.original != "Sixth" {
				t.Fatalf("clicked Sixth, opened %q", page.workflowEditor.original)
			}
			return
		}
	}
	t.Fatal("workflow missing from visible rows")
}

func TestWorkflowPortsPanToOffscreenStages(t *testing.T) {
	d := testWorkflowEditor(t, 50)
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "z"} {
		d.e.draft.Stages[id] = fleet.WorkflowStage{Agent: "reviewer"}
	}
	d.click(d.at("write", "[+]"))
	// The destination is outside the current viewport. Scrolling moves
	// the selection without losing the source of the in-progress wire.
	for range 12 {
		d.mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, image.Pt(3, 6))
	}
	d.click(d.at(" a ", ""))
	if got := d.e.draft.Stages["a"].Inputs["write"]; got != "stages.write.output" {
		t.Fatal(got)
	}
}

func TestWorkflowStageNameSuggestions(t *testing.T) {
	w := fleet.Workflow{Stages: map[string]fleet.WorkflowStage{"stage_2_steps": {}, "stage_2_steps_2": {}}}
	if got := suggestedStageID(w, "2 steps"); got != "stage_2_steps_3" {
		t.Fatal(got)
	}
	if got := suggestedStageID(w, "review-agent"); got != "review-agent" {
		t.Fatal(got)
	}
}

// The button and I switch between one instance for the run and one per stage.
func TestWorkflowSingleInstanceToggle(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	if d.e.draft.InstancePerStage {
		t.Fatal("a workflow starts with an instance per stage")
	}
	d.click(d.at("[Single instance: on]", ""))
	if !d.e.draft.InstancePerStage || !d.e.dirty || !strings.Contains(ansi.Strip(d.m.View()), "[Single instance: off]") {
		t.Fatalf("after the click: per stage %v, dirty %v", d.e.draft.InstancePerStage, d.e.dirty)
	}
	if d.e.base.InstancePerStage {
		t.Fatal("the saved definition changed before a save")
	}
	d.key("I")
	if d.e.draft.InstancePerStage || !strings.Contains(ansi.Strip(d.m.View()), "[Single instance: on]") {
		t.Fatal("I did not switch it back")
	}
}

// A notify stage is added beside the agents, says what its message is, and
// takes a message, empty or quoting an input; the agent and decision keys
// leave it as it is.
func TestWorkflowNotifyStageInTheEditor(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	enter := func() { d.send(tea.KeyMsg{Type: tea.KeyEnter}) }
	d.key("a")
	for d.e.fields[0].choices[d.e.choice] != notifyChoice {
		d.key("j")
	}
	enter()
	if d.e.input.Placeholder != "notify" {
		t.Fatalf("suggested ID %q", d.e.input.Placeholder)
	}
	enter()
	s, ok := d.e.draft.Stages["notify"]
	if !ok || s.Notify == nil || s.Agent != "" || d.e.selected != "notify" {
		t.Fatalf("added %+v, selected %s", s, d.e.selected)
	}
	view := ansi.Strip(d.m.View())
	for _, want := range []string{"✉ notify", "notify  ·  ✉ notify", "Message: (empty: says the run reached notify)", "m message"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	d.key("m")
	d.e.input.SetValue("Done: {{event.title}}")
	enter()
	if got := d.e.draft.Stages["notify"].Notify.Message; got != "Done: {{event.title}}" {
		t.Fatalf("message %q", got)
	}
	d.key("m")
	d.e.input.SetValue("")
	enter()
	if got := d.e.draft.Stages["notify"].Notify; got == nil || got.Message != "" || d.e.op != "" {
		t.Fatalf("emptied: %+v, op %q, %s", got, d.e.op, d.e.message)
	}
	for _, k := range []string{"g", "D"} {
		d.key(k)
		if d.e.op != "" || d.e.draft.Stages["notify"].Agent != "" || len(d.e.draft.Decisions) != 0 || !strings.Contains(d.e.message, "notifies") {
			t.Fatalf("%s on a notify stage: op %q, %s", k, d.e.op, d.e.message)
		}
	}
}

func TestWorkflowRunLinesShowNotifications(t *testing.T) {
	lines, problem := workflowRunLines([]byte(`{"status":"succeeded","round":1,"notifications":[{"stage":"tell","round":1,"message":"PR 7 needs you"}],"visits":[{"stage":"tell","instance":"","status":"succeeded","round":1}]}`))
	text := strings.Join(lines, "\n")
	if problem != "" || !strings.Contains(text, "Notifications\n  ✉ tell (round 1): PR 7 needs you") || !strings.Contains(text, "  notify stage") {
		t.Fatalf("%s\n%s", problem, text)
	}
}

// L sets the workflow's memory limit; 0 takes it off, and nonsense is refused.
func TestWorkflowMemoryLimitInTheEditor(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	enter := func() { d.send(tea.KeyMsg{Type: tea.KeyEnter}) }
	if view := ansi.Strip(d.m.View()); !strings.Contains(view, "Memory: no limit") || !strings.Contains(view, "L memory") {
		t.Fatalf("no memory button in\n%s", view)
	}
	d.key("L")
	d.e.input.SetValue("12.5 GB")
	enter()
	if d.e.draft.MemoryLimitGB != 12.5 || !d.e.dirty || d.e.op != "" {
		t.Fatalf("limit %v, dirty %v, op %q, %s", d.e.draft.MemoryLimitGB, d.e.dirty, d.e.op, d.e.message)
	}
	if view := ansi.Strip(d.m.View()); !strings.Contains(view, "Memory: 12.5 GB") {
		t.Fatalf("no limit shown in\n%s", view)
	}
	d.key("L")
	if d.e.input.Value() != "12.5" {
		t.Fatalf("the form starts from %q", d.e.input.Value())
	}
	d.e.input.SetValue("-3")
	enter()
	if d.e.draft.MemoryLimitGB != 12.5 || !strings.Contains(d.e.message, "from 0 (no limit)") {
		t.Fatalf("a negative limit: %v, %s", d.e.draft.MemoryLimitGB, d.e.message)
	}
	d.send(tea.KeyMsg{Type: tea.KeyEsc})
	d.key("L")
	d.e.input.SetValue("0")
	enter()
	if view := ansi.Strip(d.m.View()); d.e.draft.MemoryLimitGB != 0 || !strings.Contains(view, "Memory: no limit") {
		t.Fatalf("taken off: %v, %s\n%s", d.e.draft.MemoryLimitGB, d.e.message, view)
	}
}

// T sets the workflow's stage timeout; 0 goes back to the default, and
// nonsense is refused.
func TestWorkflowStageTimeoutInTheEditor(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	enter := func() { d.send(tea.KeyMsg{Type: tea.KeyEnter}) }
	if view := ansi.Strip(d.m.View()); !strings.Contains(view, "Stage timeout: 12h") || !strings.Contains(view, "T timeout") {
		t.Fatalf("no stage timeout button in\n%s", view)
	}
	d.key("T")
	if d.e.input.Value() != "0" {
		t.Fatalf("the form starts from %q", d.e.input.Value())
	}
	d.e.input.SetValue("2h30m")
	enter()
	if d.e.draft.StageTimeoutMinutes != 150 || !d.e.dirty || d.e.op != "" {
		t.Fatalf("timeout %v, dirty %v, op %q, %s", d.e.draft.StageTimeoutMinutes, d.e.dirty, d.e.op, d.e.message)
	}
	if view := ansi.Strip(d.m.View()); !strings.Contains(view, "Stage timeout: 2h30m") {
		t.Fatalf("no timeout shown in\n%s", view)
	}
	d.key("T")
	if d.e.input.Value() != "2h30m" {
		t.Fatalf("the form starts from %q", d.e.input.Value())
	}
	d.e.input.SetValue("soon")
	enter()
	if d.e.draft.StageTimeoutMinutes != 150 || !strings.Contains(d.e.message, "such as 12h") {
		t.Fatalf("nonsense: %v, %s", d.e.draft.StageTimeoutMinutes, d.e.message)
	}
	d.send(tea.KeyMsg{Type: tea.KeyEsc})
	d.key("T")
	d.e.input.SetValue("0")
	enter()
	if view := ansi.Strip(d.m.View()); d.e.draft.StageTimeoutMinutes != 0 || !strings.Contains(view, "Stage timeout: 12h") {
		t.Fatalf("back to the default: %v, %s\n%s", d.e.draft.StageTimeoutMinutes, d.e.message, view)
	}
}

func TestWorkflowWayBackInTheEditor(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	enter := func() { d.send(tea.KeyMsg{Type: tea.KeyEnter}) }
	pick := func(value string) {
		t.Helper()
		for i, c := range d.e.fields[len(d.e.values)].choices {
			if c == value {
				d.e.choice = i
				enter()
				return
			}
		}
		t.Fatalf("no choice %q in %v", value, d.e.fields[len(d.e.values)].choices)
	}
	d.e.draft.Stages["review"] = fleet.WorkflowStage{Agent: "reviewer", Inputs: map[string]string{"draft": "stages.write.output"}}
	d.e.selected = "review"
	d.key("B")
	if d.e.op != "back" || !reflect.DeepEqual(d.e.fields[0].choices, []string{"write", "review"}) {
		t.Fatalf("op %q, targets %v", d.e.op, d.e.fields[0].choices)
	}
	pick("write")
	enter() // the default of 3 returns
	pick(fleet.BackContinue)
	if got := d.e.draft.Stages["review"].Back; got == nil || *got != (fleet.WorkflowBack{To: "write", MaxReturns: 3, OnLimit: fleet.BackContinue}) {
		t.Fatalf("back %+v, %s", got, d.e.message)
	}
	if got := d.e.draft.Stages["write"].ReturnInputs; !reflect.DeepEqual(got, map[string]string{"review": "previous.review.output"}) {
		t.Fatalf("write's feedback %v", got)
	}
	if err := d.e.draft.Validate([]fleet.Agent{{Name: "writer"}, {Name: "reviewer"}}); err != nil {
		t.Fatal(err)
	}
	if view := ansi.Strip(d.m.View()); !strings.Contains(view, "↺ back to write every time it is done  ·  max 3, then goes on") {
		t.Fatalf("no way back in\n%s", view)
	}
	d.key("D")
	if d.e.op != "" || !strings.Contains(d.e.message, "goes back to write every time") {
		t.Fatalf("decision on a stage that goes back: op %q, %s", d.e.op, d.e.message)
	}
	// Run it again instead: the feedback moves with it.
	d.key("B")
	if d.e.fields[2].choices[0] != fleet.BackContinue {
		t.Fatalf("the current outcome is not first: %v", d.e.fields[2].choices)
	}
	pick("review")
	enter()
	enter()
	if got := d.e.draft.Stages["review"]; got.Back.To != "review" || len(d.e.draft.Stages["write"].ReturnInputs) != 0 || got.ReturnInputs["review"] != "previous.review.output" {
		t.Fatalf("moved: review %+v, write %+v", got, d.e.draft.Stages["write"])
	}
	d.key("x")
	pick("back to review")
	if d.e.draft.Stages["review"].Back != nil {
		t.Fatal("the way back is still there")
	}
}

// In a running run's view, S asks before it stops the run, and the reply
// reloads the view. A run that is over has nothing to stop.
func TestWorkflowRunStopInTheHistory(t *testing.T) {
	d := testWorkflowEditor(t, 118)
	const id = "112233445566778899aabbcc"
	d.e.history = workflowHistory{open: true, fleet: "alpha", name: "Review", id: id}
	d.send(workflowHistoryMsg{fleet: "alpha", name: "Review", id: id, data: []byte(`{"status":"running","round":1,"visits":[{"stage":"write","instance":"wf-1","status":"running","round":1}]}`)})
	h := &d.e.history
	if view := ansi.Strip(d.m.View()); h.status != "running" || !strings.Contains(view, "[Stop]") {
		t.Fatalf("no Stop for a running run: %q\n%s", h.status, view)
	}
	d.key("S")
	if !h.confirmStop || !strings.Contains(h.message, "S again to stop") {
		t.Fatalf("S did not ask first: %v %q", h.confirmStop, h.message)
	}
	d.send(tea.KeyMsg{Type: tea.KeyEsc})
	if h.confirmStop || h.id != id || h.message != "" {
		t.Fatalf("esc should keep the run and its view: %v %q %q", h.confirmStop, h.id, h.message)
	}
	d.key("S")
	d.key("S")
	if h.confirmStop || h.message != "Stopping…" {
		t.Fatalf("the second S did not stop: %v %q", h.confirmStop, h.message)
	}
	// Clicking the button is the same as S.
	d.e.history.confirmStop = false
	d.click(d.at("[Stop]", ""))
	if !h.confirmStop {
		t.Fatal("clicking Stop did not ask")
	}
	h.confirmStop, h.message = false, "Stopping…"
	d.send(workflowStopMsg{fleet: "alpha", name: "Review", id: id, status: "stopped"})
	if h.message != "Run stopped" {
		t.Fatalf("after the reply: %q", h.message)
	}
	d.send(workflowHistoryMsg{fleet: "alpha", name: "Review", id: id, data: []byte(`{"status":"stopped","round":1,"visits":[{"stage":"write","instance":"wf-1","status":"cancelled","round":1}]}`)})
	if view := ansi.Strip(d.m.View()); strings.Contains(view, "[Stop]") {
		t.Fatalf("a stopped run still offers Stop\n%s", view)
	}
	d.key("S")
	if h.confirmStop {
		t.Fatal("S asked to stop a run that is over")
	}
}
