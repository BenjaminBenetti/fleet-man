package tui

import (
	"context"
	"fmt"
	"image"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"google.golang.org/protobuf/proto"
)

type workflowField struct {
	label, initial, hint string
	choices              []string
	// values are what the choices stand for, if not for themselves.
	values []string
}

const newStageID = "New stage ID"

type workflowEditor struct {
	fleet, selected, original, message string
	base, draft                        fleet.Workflow
	dirty                              bool
	op                                 string
	fields                             []workflowField
	values                             []string
	choice                             int
	input                              textinput.Model
	history                            workflowHistory
	hits                               []workflowHit
	wireFrom, wireHover                string
	dragging                           bool
	wireCursor                         image.Point
}

func (p *fleetPage) openWorkflowEditor(m *model, name string, idx int) tea.Cmd {
	f := m.st.Fleets[name]
	if f == nil {
		return nil
	}
	e := workflowEditor{fleet: name, draft: fleet.Workflow{Stages: map[string]fleet.WorkflowStage{}}, input: newAutomationInput()}
	if idx >= 0 {
		if idx >= len(f.Settings.Workflows) {
			return nil
		}
		w := f.Settings.Workflows[idx]
		e.base = w
		e.draft = w.Clone()
		e.selected = w.EntryStage
		e.original = w.Name
	}
	p.workflowEditor = e
	p.mode = viewWorkflow
	m.message = ""
	if idx < 0 {
		return p.workflowEditor.form("name", workflowField{label: "Workflow name"})
	}
	return nil
}

func (e *workflowEditor) form(op string, fields ...workflowField) tea.Cmd {
	for _, f := range fields {
		if f.choices != nil && len(f.choices) == 0 {
			e.message = "No available choices for " + f.label
			return nil
		}
	}
	e.clearWire()
	e.op = op
	e.fields = fields
	e.values = nil
	e.message = ""
	return e.nextField()
}
func (e *workflowEditor) nextField() tea.Cmd {
	e.message = ""
	f := e.fields[len(e.values)]
	e.choice = 0
	if f.choices != nil {
		if i := slices.Index(f.choices, f.initial); i >= 0 {
			e.choice = i
		}
		e.input.Blur()
		return nil
	}
	e.input.Placeholder = ""
	if (e.op == "connect" || e.op == "previous") && len(e.values) == 1 {
		source, target := e.selected, e.values[0]
		if e.op == "previous" {
			source, target = target, source
		}
		e.input.Placeholder = availableInputName(e.draft.Stages[target], source)
	}
	if f.label == newStageID {
		agent := e.op
		if e.op == "add" {
			agent = e.values[0]
		}
		e.input.Placeholder = suggestedStageID(e.draft, agent)
	}
	if e.op == "rename" && len(e.values) == 1 {
		f.initial = e.values[0]
	}
	e.input.SetValue(f.initial)
	e.input.CursorEnd()
	return e.input.Focus()
}

func (p *fleetPage) updateWorkflowEditor(m *model, msg tea.Msg) tea.Cmd {
	e := &p.workflowEditor
	if e.history.open {
		return p.updateWorkflowHistory(m, msg)
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	if e.op != "" {
		if key.String() == "esc" {
			e.op = ""
			e.input.Blur()
			return nil
		}
		field := e.fields[len(e.values)]
		if key.String() == "enter" {
			value := strings.TrimSpace(e.input.Value())
			if field.choices != nil {
				value = field.choices[e.choice]
				if field.values != nil {
					value = field.values[e.choice]
				}
			}
			if value == "" && e.input.Placeholder != "" && field.choices == nil {
				value = e.input.Placeholder
			}
			// An empty message is the default one.
			if value == "" && e.op != "message" {
				e.message = "Enter a value for " + field.label
				return nil
			}
			if (e.op == "return" && len(e.values) == 3) || (e.op == "review" && len(e.values) == 1) || (e.op == "back" && len(e.values) == 1) {
				if n, err := strconv.ParseInt(value, 10, 32); err != nil || n <= 0 {
					e.message = "Maximum returns must be a positive integer"
					return nil
				}
			}
			if field.label == newStageID {
				if _, ok := fleet.WorkflowSource("stages."+value+".output", "stages"); !ok {
					e.message = "Use letters, digits, underscores or hyphens for the stage ID, starting with a letter or underscore"
					return nil
				}
			}
			if e.op == "actions" {
				e.op = ""
				for _, a := range e.stageActions() {
					if a.label == value {
						return p.updateWorkflowEditor(m, workflowKey(a.key))
					}
				}
				return nil
			}
			if e.op == "decision" {
				return e.decisionFields(value)
			}
			// By place, not by name: an agent may have the name of either.
			if e.op == "add" && len(e.values) == 0 {
				switch e.choice {
				case len(field.choices) - 2:
					return e.form("notify", workflowField{label: newStageID})
				case len(field.choices) - 1:
					return e.form("start", workflowField{label: "Workflow to start", choices: e.startTargets(e.fleetWorkflows(m)),
						hint: "It gets this stage’s inputs as its trigger payload. This run does not wait for it."},
						workflowField{label: newStageID})
				}
			}
			e.values = append(e.values, value)
			if len(e.values) < len(e.fields) {
				return e.nextField()
			}
			if e.op == "discard" {
				p.mode = viewNormal
				return nil
			}
			if err := e.applyEdit(e.fleetWorkflows(m)); err != nil {
				e.message = err.Error()
				e.values = e.values[:len(e.values)-1]
				return nil
			}
			e.op = ""
			e.input.Blur()
			e.message = ""
			e.dirty = true
			return nil
		}
		if field.choices != nil {
			switch key.String() {
			case "down", "j":
				e.choice = min(len(field.choices)-1, e.choice+1)
			case "up", "k":
				e.choice = max(0, e.choice-1)
			}
			return nil
		}
		var cmd tea.Cmd
		e.input, cmd = e.input.Update(key)
		return cmd
	}
	f := m.st.Fleets[e.fleet]
	if f == nil {
		p.mode = viewNormal
		return nil
	}
	ids := workflowStageOrder(e.draft)
	pos := slices.Index(ids, e.selected)
	stage := e.draft.Stages[e.selected]
	choose := func(label string, values []string) workflowField {
		return workflowField{label: label, choices: append([]string{}, values...)}
	}
	typed := func(label, initial string) workflowField { return workflowField{label: label, initial: initial} }
	agents := make([]string, 0, len(f.Settings.Agents))
	for _, a := range f.Settings.Agents {
		agents = append(agents, a.Name)
	}
	if e.wireFrom != "" {
		switch key.String() {
		case "esc", "q":
			e.clearWire()
			e.message = ""
			return nil
		case "enter":
			e.connectWire(e.selected)
			return nil
		case "left", "up", "k", "right", "down", "j", "tab":
			// Let navigation pan the graph to off-screen destinations.
		default:
			return nil
		}
	}
	switch key.String() {
	case "esc", "q":
		if e.dirty {
			return e.form("discard", choose("Discard unsaved changes? Esc keeps editing", []string{"Discard and close"}))
		}
		p.mode = viewNormal
	case "s", "ctrl+s":
		existing, exists := fleet.FindWorkflow(f.Settings.Workflows, e.draft.Name)
		if exists && e.original == "" {
			e.message = "A workflow already has that name"
			return nil
		}
		if e.original != "" && (!exists || !proto.Equal(protoconv.WorkflowsToProto([]fleet.Workflow{e.base})[0], protoconv.WorkflowsToProto([]fleet.Workflow{existing})[0])) {
			e.message = "This workflow changed in another editor. Reopen it to load the saved version."
			return nil
		}
		set, err := fleet.UpsertWorkflow(f.Settings, e.draft)
		if err == nil {
			var warnings []string
			err = mutate(func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
				res, err := svc.SetFleetSettings(ctx, &fleetgrpc.SetFleetSettingsRequest{Fleet: e.fleet, Settings: protoconv.FleetSettingsToProto(set), ExpectedSettings: protoconv.FleetSettingsToProto(f.Settings)})
				warnings = res.GetWarnings()
				return err
			})
			if err == nil {
				f.Settings = set
				p.noteSaveWarnings(m, warnings)
				p.buildRows(m)
			}
		}
		if err != nil {
			e.message = err.Error()
			return nil
		}
		e.original = e.draft.Name
		e.base = e.draft.Clone()
		e.draft = e.draft.Clone()
		e.dirty = false
		e.message = "Saved " + e.draft.Name
	case "H":
		if e.original != "" {
			return p.openWorkflowHistory()
		}
	case "I":
		e.draft.InstancePerStage = !e.draft.InstancePerStage
		e.dirty = true
		e.message = "A run creates one instance and runs every stage there, each in a session of its own"
		if e.draft.InstancePerStage {
			e.message = "Each stage runs in an instance of its own"
		}
	case "L":
		return e.form("memory", typed("Memory limit in GB, 0 for none: while this workflow's runs use more, new runs and stages that need an instance wait", formatGB(e.draft.MemoryLimitGB)))
	case "T":
		return e.form("timeout", typed("Stage timeout (12h, 90m, 1h30m), 0 for the default of "+fleet.FormatTimeout(fleet.DefaultWorkflowStageTimeout)+": how long each stage may take before the run fails", stageTimeoutText(e.draft.StageTimeoutMinutes)))
	case "R":
		labels, _ := e.returnChoices()
		hint := "Now the result is that of the stage that ends the run. A run returns only the names given here once there is one."
		if len(e.draft.Returns) > 0 {
			hint = "Returns now: " + e.returnsText()
		}
		return e.form("returns", workflowField{label: "Name in the result a run ends with", hint: hint}, choose("Its value", labels))
	case "a":
		return e.form("add", addField(agents), typed(newStageID, ""))
	case "n":
		if e.original == "" {
			return e.form("name", typed("Workflow name", e.draft.Name))
		}
	case "left", "up", "k":
		if pos > 0 {
			e.selected = ids[pos-1]
		}
	case "right", "down", "j", "tab":
		if pos+1 < len(ids) {
			e.selected = ids[pos+1]
		}
	default:
		if pos < 0 {
			return nil
		}
		if stage.Notify != nil {
			switch key.String() {
			case "m":
				message := typed("Message: {{input}} or {{input.field}} quotes an input; empty says the run reached it", stage.Notify.Message)
				return e.form("message", message)
			case "g", "D", "r", "f":
				e.message = e.selected + " notifies: it has no agent, and nothing decides on its result. m edits its message"
				return nil
			}
		}
		if stage.Start != nil {
			switch key.String() {
			case "m":
				target := choose("Workflow to start", e.startTargets(f.Settings.Workflows))
				target.initial = stage.Start.Workflow
				if !slices.Contains(target.choices, stage.Start.Workflow) {
					target.hint = "It starts " + stage.Start.Workflow + " now, which the fleet does not have."
				}
				return e.form("target", target)
			case "W":
				if d, _, ok := e.draft.DecisionAfter(e.selected); ok && stage.Start.Wait {
					e.message = "Decision " + d + " reads how that run ended: remove it in fleet gui or with fleet workflow apply first"
					return nil
				}
				stage.Start = &fleet.WorkflowStart{Workflow: stage.Start.Workflow, Wait: !stage.Start.Wait}
				e.draft.Stages[e.selected] = stage
				e.dirty = true
				e.message = e.selected + " is done as soon as " + stage.Start.Workflow + " has started"
				if stage.Start.Wait {
					e.message = e.selected + " waits until " + stage.Start.Workflow + " has ended, and gets its result"
				}
				return nil
			case "g", "D", "r", "f":
				e.message = e.selected + " starts a workflow: it has no agent, and nothing decides on its result. m changes the workflow"
				if stage.Start.Wait {
					e.message = e.selected + " starts a workflow: it has no agent. Decide on its result in fleet gui or with fleet workflow apply"
				}
				return nil
			case "b":
				e.message = e.selected + " starts a workflow: it takes no feedback from a previous round"
				return nil
			case "B":
				e.message = e.selected + " starts a workflow: it has no way back"
				return nil
			}
		}
		switch key.String() {
		case "g":
			return e.form("agent", choose("Agent definition", agents))
		case "e":
			e.draft.EntryStage = e.selected
			e.dirty = true
		case "c":
			ancestors := e.draft.Ancestors(e.selected)
			targets := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == e.draft.EntryStage || ancestors[id] })
			return e.form("connect", choose("Send "+e.selected+"’s result to", targets), typed("Read this result as", ""))
		case "i":
			return e.form("payload", typed("Name for the trigger payload", "event"))
		case "b":
			return e.form("previous", choose("Send a previous result back to "+e.selected, ids), typed("Read this feedback as", ""))
		case "M":
			options := make([]string, 0, len(workflowStageActions))
			for _, action := range e.stageActions() {
				options = append(options, action.label)
			}
			return e.form("actions", choose("Actions for "+e.selected, options))
		case "B":
			if d, _, ok := e.draft.DecisionAfter(e.selected); ok {
				e.message = "Decision " + d + " reads " + e.selected + "’s result: make the way back one of its cases, in fleet gui or with fleet workflow apply"
				return nil
			}
			if len(stage.Routes) > 0 {
				e.message = e.selected + " has routes of its own: add a loop back to them (r), or remove them (x) first"
				return nil
			}
			limit, outcomes := "3", backOutcomes
			if b := stage.Back; b != nil {
				limit = strconv.Itoa(int(b.MaxReturns))
				outcomes = append([]string{b.OnLimit}, slices.DeleteFunc(slices.Clone(backOutcomes), func(o string) bool { return o == b.OnLimit })...)
			}
			return e.form("back",
				workflowField{label: "Every time " + e.selected + " is done, go back to", choices: e.backTargets(),
					hint: "Its result goes back as feedback. A decision that leads to " + e.selected + " ends the loop by choosing another case."},
				typed("Maximum returns", limit),
				workflowField{label: "After the limit", choices: outcomes, hint: "continue goes on to the stages that read its result."})
		case "D", "r", "f":
			if stage.Back != nil {
				e.message = e.selected + " goes back to " + stage.Back.To + " every time, so nothing would read a decision: remove that way back (x) first"
				return nil
			}
			// A decision node is edited in the GUI or as YAML; keep it whole.
			if d, _, ok := e.draft.DecisionAfter(e.selected); ok {
				e.message = "Decision " + d + " routes on " + e.selected + ": edit it in fleet gui or with fleet workflow apply"
				return nil
			}
			switch key.String() {
			case "r":
				return e.decisionFields(loopRule)
			case "f":
				return e.decisionFields(finishRule)
			}
			return e.openDecision()
		case "w":
			names := slices.AppendSeq([]string{}, maps.Keys(stage.Inputs))
			names = slices.AppendSeq(names, maps.Keys(stage.ReturnInputs))
			slices.Sort(names)
			return e.form("rename", choose("Choose an input to rename", names), typed("Read this result as", ""))
		case "x":
			var links []string
			for _, k := range slices.Sorted(maps.Keys(stage.Inputs)) {
				links = append(links, "input "+k)
			}
			for _, k := range slices.Sorted(maps.Keys(stage.ReturnInputs)) {
				links = append(links, "previous "+k)
			}
			for _, k := range slices.Sorted(maps.Keys(stage.Routes)) {
				links = append(links, "route "+k)
			}
			if stage.Back != nil {
				links = append(links, "back to "+stage.Back.To)
			}
			return e.form("unlink", choose("Remove binding or route", links))
		case "d":
			return e.form("delete", choose("Remove stage and its connections?", []string{e.selected}))
		}
	}
	return nil
}

func switchField(s fleet.WorkflowStage) string {
	if s.SwitchOn != "" {
		return s.SwitchOn
	}
	return "output.decision"
}

// giveFeedback lets stage to read from's result when from sends the run back to
// it. A notify or start stage reads no feedback: it does the same each time.
func (e *workflowEditor) giveFeedback(to, from string) {
	target := e.draft.Stages[to]
	ref := "previous." + from + ".output"
	if target.Agentless() || slices.Contains(slices.Collect(maps.Values(target.ReturnInputs)), ref) {
		return
	}
	if target.ReturnInputs == nil {
		target.ReturnInputs = map[string]string{}
	}
	target.ReturnInputs[availableInputName(target, from)] = ref
	e.draft.Stages[to] = target
}

// applyEdit applies the form to the draft. workflows are the fleet's.
func (e *workflowEditor) applyEdit(workflows []fleet.Workflow) error {
	v := e.values
	id := e.selected
	s := e.draft.Stages[id]
	switch e.op {
	case "name":
		// Under a taken name, a stage that starts this workflow could not be
		// told from one that starts the saved workflow.
		if _, taken := fleet.FindWorkflow(workflows, v[0]); taken {
			return fmt.Errorf("the fleet already has a workflow %q", v[0])
		}
		// A new workflow that starts itself still does under its new name.
		for _, st := range e.draft.Stages {
			if st.Start != nil && st.Start.Workflow == e.draft.Name {
				st.Start.Workflow = v[0]
			}
		}
		e.draft.Name = v[0]
		return nil
	case "memory":
		gb, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(v[0])), "GB")), 64)
		if err != nil || math.IsNaN(gb) || gb < 0 || gb > fleet.MaxWorkflowMemoryLimitGB {
			return fmt.Errorf("enter a number of GB from 0 (no limit) to %d", fleet.MaxWorkflowMemoryLimitGB)
		}
		e.draft.MemoryLimitGB = gb
		return nil
	case "timeout":
		minutes, err := fleet.ParseStageTimeout(v[0])
		if err != nil {
			return err
		}
		e.draft.StageTimeoutMinutes = minutes
		return nil
	case "returns":
		_, refs := e.returnChoices()
		if refs[v[1]] == "" {
			if _, ok := e.draft.Returns[v[0]]; !ok {
				return fmt.Errorf("a run returns no %q", v[0])
			}
			delete(e.draft.Returns, v[0])
			return nil
		}
		if e.draft.Returns == nil {
			e.draft.Returns = map[string]string{}
		}
		e.draft.Returns[v[0]] = refs[v[1]]
		return nil
	case "add", "notify", "start":
		id = v[len(v)-1]
		if _, dup := e.draft.Stages[id]; dup {
			return fmt.Errorf("stage %s already exists", id)
		}
		s = fleet.WorkflowStage{Inputs: map[string]string{}}
		switch e.op {
		case "notify":
			s.Notify = &fleet.WorkflowNotify{}
		case "start":
			s.Start = &fleet.WorkflowStart{Workflow: v[0]}
		default:
			s.Agent = v[0]
		}
		if len(e.draft.Stages) == 0 {
			e.draft.EntryStage = id
			s.Inputs["event"] = "run.trigger_payload"
		}
		e.selected = id
	case "agent":
		s.Agent = v[0]
	case "message":
		s.Notify = &fleet.WorkflowNotify{Message: v[0]}
	case "target":
		s.Start = &fleet.WorkflowStart{Workflow: v[0], Wait: s.Start != nil && s.Start.Wait}
	case "connect", "payload", "previous":
		var ref, k string
		switch e.op {
		case "connect":
			ref = "stages." + id + ".output"
			id = v[0]
			s = e.draft.Stages[id]
			k = v[1]
		case "payload":
			k = v[0]
			ref = "run.trigger_payload"
		case "previous":
			k = v[1]
			ref = "previous." + v[0] + ".output"
		}
		if _, ok := s.Inputs[k]; ok {
			return fmt.Errorf("input %s exists; unlink it to replace it", k)
		}
		if _, ok := s.ReturnInputs[k]; ok {
			return fmt.Errorf("return input %s already exists", k)
		}
		if e.op == "previous" {
			if s.ReturnInputs == nil {
				s.ReturnInputs = map[string]string{}
			}
			s.ReturnInputs[k] = ref
		} else {
			if s.Inputs == nil {
				s.Inputs = map[string]string{}
			}
			s.Inputs[k] = ref
		}
	case "rename":
		old, name := v[0], v[1]
		if old == name {
			return nil
		}
		if _, exists := s.Inputs[name]; exists {
			return fmt.Errorf("%q is already in use", name)
		}
		if _, exists := s.ReturnInputs[name]; exists {
			return fmt.Errorf("%q is already in use", name)
		}
		bindings := s.Inputs
		if _, ok := bindings[old]; !ok {
			bindings = s.ReturnInputs
		}
		ref, exists := bindings[old]
		if !exists {
			return fmt.Errorf("input %q no longer exists", old)
		}
		delete(bindings, old)
		bindings[name] = ref
	case "review":
		limit, err := strconv.ParseInt(v[1], 10, 32)
		if err != nil || limit <= 0 {
			return fmt.Errorf("maximum returns must be a positive integer")
		}
		if len(s.Routes) > 0 || !slices.Contains(e.returnTargets(), v[0]) {
			return fmt.Errorf("choose an earlier stage for this new decision")
		}
		e.giveFeedback(v[0], id)
		s.SwitchOn = "output.decision"
		s.Routes = map[string]fleet.WorkflowRoute{
			"approve": {Finish: "succeeded"},
			"reject":  {ReturnTo: v[0], MaxReturns: fleet.ReturnLimit(limit), OnLimit: "needs_attention"},
		}
	case "back":
		n, err := strconv.ParseInt(v[1], 10, 32)
		if err != nil || n <= 0 {
			return fmt.Errorf("maximum returns must be a positive integer")
		}
		if !slices.Contains(e.backTargets(), v[0]) {
			return fmt.Errorf("choose %s or a stage before it", id)
		}
		was := ""
		if s.Back != nil {
			was = s.Back.To
		}
		s.Back = &fleet.WorkflowBack{To: v[0], MaxReturns: fleet.ReturnLimit(n), OnLimit: v[2]}
		e.draft.Stages[id] = s
		ref := "previous." + id + ".output"
		// Moved elsewhere: the feedback it gave where it went before, unless
		// another return still goes there.
		if t, ok := e.draft.Stages[was]; ok && was != v[0] && !e.draft.ReturnsTo(was) {
			for k, r := range t.ReturnInputs {
				if r == ref {
					delete(t.ReturnInputs, k)
				}
			}
			e.draft.Stages[was] = t
		}
		e.giveFeedback(v[0], id)
		return nil
	case "return", "finish":
		route := fleet.WorkflowRoute{}
		if e.op == "return" {
			n, err := strconv.ParseInt(v[3], 10, 32)
			if err != nil || n <= 0 {
				return fmt.Errorf("maximum returns must be a positive integer")
			}
			route.ReturnTo = v[2]
			route.MaxReturns = fleet.ReturnLimit(n)
			route.OnLimit = v[4]
		} else {
			route.Finish = v[2]
		}
		s.SwitchOn = v[0]
		if s.Routes == nil {
			s.Routes = map[string]fleet.WorkflowRoute{}
		}
		s.Routes[v[1]] = route
	case "unlink":
		kind, k, _ := strings.Cut(v[0], " ")
		switch kind {
		case "input":
			delete(s.Inputs, k)
		case "previous":
			delete(s.ReturnInputs, k)
		case "route":
			delete(s.Routes, k)
			if len(s.Routes) == 0 {
				s.SwitchOn = ""
			}
		case "back":
			s.Back = nil
		}
	case "delete":
		e.draft = e.draft.WithoutStage(id)
		e.selected = ""
		if ids := workflowStageOrder(e.draft); len(ids) > 0 {
			e.selected = ids[0]
		}
		if e.draft.EntryStage == id {
			e.draft.EntryStage = e.selected
		}
		return nil
	}
	e.draft.Stages[id] = s
	return nil
}
