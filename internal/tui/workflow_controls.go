package tui

import (
	"fmt"
	"image"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	reviewRule = "Approve or request changes"
	finishRule = "Finish on a value"
	loopRule   = "Loop back on a value"
)

var workflowStageActions = []workflowButton{
	{"Connect to another stage", "c"},
	{"Receive a previous round’s result", "b"},
	{"Rename an input", "w"},
	{"Receive the trigger payload", "i"},
	{"Go back every time", "B"},
	{"Remove a connection, route or way back", "x"},
	{"Change agent", "g"},
	{"Make entry stage", "e"},
	{"Remove stage", "d"},
}

// startStageActions are workflowStageActions for a start stage: it has no agent
// to change, takes no feedback and has no way back.
var startStageActions = append([]workflowButton{{"Change the workflow it starts", "m"}, {"Wait for the run it starts, or not", "W"}},
	slices.DeleteFunc(slices.Clone(workflowStageActions), func(a workflowButton) bool { return strings.Contains("gbB", a.key) })...)

func (e *workflowEditor) stageActions() []workflowButton {
	if e.draft.Stages[e.selected].Start != nil {
		return startStageActions
	}
	return workflowStageActions
}

// backOutcomes is what a way back may do once it went back as often as it
// may: end the run with an outcome, or go on past the stage.
var backOutcomes = []string{"needs_attention", "failed", "succeeded", fleet.BackContinue}

// backTargets are the stages a way back from the selected stage may go to:
// itself, or a stage before it.
func (e *workflowEditor) backTargets() []string {
	ancestors := e.draft.Ancestors(e.selected)
	return slices.DeleteFunc(workflowStageOrder(e.draft), func(id string) bool { return !ancestors[id] })
}

// backText says what a stage's way back does.
func backText(id string, b fleet.WorkflowBack) string {
	where := "↺ back to " + b.To
	if b.To == id {
		where = "↺ runs again"
	}
	then := "then ends " + b.OnLimit
	if b.OnLimit == fleet.BackContinue {
		then = "then goes on"
	}
	return fmt.Sprintf("%s every time it is done  ·  max %d, %s", where, b.MaxReturns, then)
}

func (e *workflowEditor) returnTargets() []string {
	ancestors := e.draft.Ancestors(e.selected)
	return slices.DeleteFunc(workflowStageOrder(e.draft), func(id string) bool {
		return id == e.selected || !ancestors[id]
	})
}

func (e *workflowEditor) openDecision() tea.Cmd {
	options := []string{finishRule}
	if len(e.returnTargets()) > 0 {
		if len(e.draft.Stages[e.selected].Routes) == 0 {
			options = append([]string{reviewRule}, options...)
		}
		options = append(options, loopRule)
	}
	return e.form("decision", workflowField{label: "Decision on " + e.selected, choices: options,
		hint: "Choose what happens when this agent publishes a result."})
}

func (e *workflowEditor) decisionFields(rule string) tea.Cmd {
	if rule == reviewRule {
		return e.form("review",
			workflowField{label: "On reject, send feedback back to", choices: e.returnTargets(),
				hint: "Fleet reads output.decision. approve finishes the run. reject sends this agent’s result back for revision."},
			workflowField{label: "Maximum returns", initial: "2", hint: "A further rejection ends the run with needs_attention."})
	}
	path := workflowField{label: "Which output field holds the decision?", initial: switchField(e.draft.Stages[e.selected]),
		hint: "For an agent result like {\"decision\":\"approve\"}, use output.decision."}
	outcomes := []string{"succeeded", "needs_attention", "failed"}
	if rule == loopRule {
		return e.form("return", path, workflowField{label: "Loop when the value equals", initial: "reject"},
			workflowField{label: "Return to stage", choices: e.returnTargets()},
			workflowField{label: "Maximum returns", initial: "2"}, workflowField{label: "After the limit", choices: []string{"needs_attention", "failed", "succeeded"}})
	}
	return e.form("finish", path, workflowField{label: "Finish when the value equals", initial: "approve"},
		workflowField{label: "Finish outcome", choices: outcomes})
}

// notifyChoice is the add form's choice of a notify stage, beside the agents:
// it tells the user instead of running one (fleet.WorkflowNotify).
const notifyChoice = "✉ notify: a desktop notification"

// startChoice is its choice of a start stage, which starts another workflow
// (fleet.WorkflowStart).
const startChoice = "▶ start a workflow"

// agentLabel is an agent's name as the editor shows it. An agent may have any
// name: one that starts with a mark of a stage without an agent says that it is
// an agent.
func agentLabel(name string) string {
	if first := strings.TrimSpace(name); strings.HasPrefix(first, "✉") || strings.HasPrefix(first, "▶") {
		return "agent " + name
	}
	return name
}

// addField is the add form's first field: the agents, then the stages without
// one, which are always its last two choices.
func addField(agents []string) workflowField {
	f := workflowField{label: "Agent definition", values: append(slices.Clone(agents), notifyChoice, startChoice)}
	for _, name := range agents {
		f.choices = append(f.choices, agentLabel(name))
	}
	f.choices = append(f.choices, notifyChoice, startChoice)
	return f
}

// startTargets are the workflows a start stage may start: the fleet's, and the
// one being edited, which may not be saved yet.
func (e *workflowEditor) startTargets(workflows []fleet.Workflow) []string {
	names := []string{}
	for _, w := range workflows {
		names = append(names, w.Name)
	}
	if e.draft.Name != "" && !slices.Contains(names, e.draft.Name) {
		names = append(names, e.draft.Name)
	}
	return names
}

// fleetWorkflows are the saved workflows of the editor's fleet.
func (e *workflowEditor) fleetWorkflows(m *model) []fleet.Workflow {
	if f := m.st.Fleets[e.fleet]; f != nil {
		return f.Settings.Workflows
	}
	return nil
}

// Agent display names may contain characters that a stage ID cannot use.
func suggestedStageID(w fleet.Workflow, agent string) string {
	base := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, agent)
	if _, ok := fleet.WorkflowSource("stages."+base+".output", "stages"); !ok {
		base = "stage_" + base
	}
	id := base
	for n := 2; ; n++ {
		if _, exists := w.Stages[id]; !exists {
			return id
		}
		id = fmt.Sprintf("%s_%d", base, n)
	}
}

func availableInputName(s fleet.WorkflowStage, source string) string {
	name := source
	for n := 2; ; n++ {
		_, input := s.Inputs[name]
		_, feedback := s.ReturnInputs[name]
		if !input && !feedback {
			return name
		}
		name = fmt.Sprintf("%s_%d", source, n)
	}
}

func (e *workflowEditor) clearWire() {
	e.wireFrom, e.wireHover = "", ""
	e.dragging = false
}

func (e *workflowEditor) connectWire(target string) {
	source := e.wireFrom
	s, ok := e.draft.Stages[target]
	if source == "" || !ok {
		return
	}
	if source == target || target == e.draft.EntryStage || e.draft.Ancestors(source)[target] {
		e.message = "Choose a downstream stage. Use Decision for a loop back."
		return
	}
	ref := "stages." + source + ".output"
	e.selected = target
	e.clearWire()
	for _, name := range slices.Sorted(maps.Keys(s.Inputs)) {
		if s.Inputs[name] == ref {
			e.message = fmt.Sprintf("Already connected. %s reads this result as %q.", target, name)
			return
		}
	}
	name := availableInputName(s, source)
	if s.Inputs == nil {
		s.Inputs = map[string]string{}
	}
	s.Inputs[name] = ref
	e.draft.Stages[target] = s
	e.dirty = true
	e.message = fmt.Sprintf("%s reads this result as %q. Click the input to rename it.", target, name)
}

type workflowHit struct {
	rect          image.Rectangle
	action, value string
	index         int
}

func workflowKey(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc", "close":
		return tea.KeyMsg{Type: tea.KeyEsc}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
}

func (p *fleetPage) workflowMouse(m *model, mouse tea.MouseMsg) tea.Cmd {
	e := &p.workflowEditor
	point := image.Pt(mouse.X, mouse.Y)
	var hit workflowHit
	// A port occupies three cells inside its stage.
	for _, h := range slices.Backward(e.hits) {
		if point.In(h.rect) {
			hit = h
			break
		}
	}
	if mouse.Button == tea.MouseButtonWheelUp || mouse.Button == tea.MouseButtonWheelDown {
		if hit.action == "" || (e.op != "" && e.fields[len(e.values)].choices == nil) {
			return nil
		}
		k := "j"
		if mouse.Button == tea.MouseButtonWheelUp {
			k = "k"
		}
		return p.updateWorkflowEditor(m, workflowKey(k))
	}
	if mouse.Action == tea.MouseActionMotion {
		if e.dragging {
			e.wireCursor = point
			e.wireHover = ""
			if hit.action == "stage" || hit.action == "port" {
				e.wireHover = hit.value
			}
		}
		return nil
	}
	if mouse.Action == tea.MouseActionRelease {
		if e.dragging && (mouse.Button == tea.MouseButtonLeft || mouse.Button == tea.MouseButtonNone) {
			e.dragging = false
			e.wireHover = ""
			if (hit.action == "stage" || hit.action == "port") && hit.value != e.wireFrom {
				e.connectWire(hit.value)
			}
		}
		return nil
	}
	if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
		return nil
	}
	switch hit.action {
	case "key":
		if e.wireFrom != "" && hit.value != "esc" {
			e.clearWire()
			e.message = ""
		}
		return p.updateWorkflowEditor(m, workflowKey(hit.value))
	case "choice":
		if e.op == "" || hit.index >= len(e.fields[len(e.values)].choices) {
			return nil
		}
		e.choice = hit.index
		return p.updateWorkflowEditor(m, workflowKey("enter"))
	case "input":
		if e.wireFrom != "" {
			return nil
		}
		return e.renameInput(hit.value)
	case "run":
		e.history.selection = hit.index
		return p.updateWorkflowEditor(m, workflowKey("enter"))
	case "stage", "port":
		if e.op != "" {
			f := e.fields[len(e.values)]
			if (e.op == "return" && len(e.values) == 2) || ((e.op == "connect" || e.op == "review" || e.op == "previous") && len(e.values) == 0) {
				if i := slices.Index(f.choices, hit.value); i >= 0 {
					e.choice = i
					return p.updateWorkflowEditor(m, workflowKey("enter"))
				}
			}
			return nil
		}
		if e.wireFrom != "" {
			if hit.action == "port" && hit.value == e.wireFrom {
				e.clearWire()
				e.message = ""
			} else {
				e.connectWire(hit.value)
			}
		} else if hit.action == "port" {
			e.wireFrom = hit.value
			e.dragging = true
			e.wireCursor = point
			e.message = ""
		} else {
			e.selected = hit.value
			e.message = ""
		}
	}
	return nil
}

func (e *workflowEditor) renameInput(name string) tea.Cmd {
	e.form("rename", workflowField{label: "Choose an input to rename", choices: []string{name}}, workflowField{label: "Read this result as"})
	e.values = []string{name}
	return e.nextField()
}

// formatGB writes a memory limit in GB without trailing zeros.
func formatGB(gb float64) string { return strconv.FormatFloat(gb, 'f', -1, 64) }

// stageTimeoutText writes a workflow's stage timeout as the editor shows it:
// "0" for the default.
func stageTimeoutText(minutes int) string {
	if minutes <= 0 {
		return "0"
	}
	return fleet.FormatTimeout(time.Duration(minutes) * time.Minute)
}

// returnNothing is the returns form's choice that takes a name away.
const returnNothing = "nothing: stop returning it"

// returnChoices are what a run may return under a name, and the reference each
// stands for, "" for nothing.
func (e *workflowEditor) returnChoices() (labels []string, refs map[string]string) {
	refs = map[string]string{}
	add := func(label, ref string) {
		labels = append(labels, label)
		refs[label] = ref
	}
	for _, id := range workflowStageOrder(e.draft) {
		add("the result of "+id, "stages."+id+".output")
	}
	add("the trigger payload", "run.trigger_payload")
	add(returnNothing, "")
	return labels, refs
}

// returnsText says what the draft returns, in one line.
func (e *workflowEditor) returnsText() string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(e.draft.Returns)) {
		from := "the trigger payload"
		if src, ok := fleet.WorkflowSource(e.draft.Returns[k], "stages"); ok {
			from = src
		}
		out = append(out, k+" ← "+from)
	}
	return strings.Join(out, ", ")
}

// returnsButton labels the editor's returns button.
func (e *workflowEditor) returnsButton() string {
	if n := len(e.draft.Returns); n > 0 {
		return fmt.Sprintf("Returns: %d", n)
	}
	return "Returns: last stage"
}

// stageTimeoutButton labels the editor's stage timeout button.
func stageTimeoutButton(minutes int) string {
	if minutes <= 0 {
		return "Stage timeout: " + fleet.FormatTimeout(fleet.DefaultWorkflowStageTimeout)
	}
	return "Stage timeout: " + stageTimeoutText(minutes)
}
