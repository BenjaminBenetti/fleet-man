package fleet

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// A workflow export is a file that takes a workflow to another fleet: the
// workflow, the agents its stages run and the triggers that start it.
// Importing it adds what the fleet does not have yet. An agent the fleet has
// already, by name or by definition, runs the stages instead of a copy, and a
// trigger the fleet has already is not added again; the user may choose
// otherwise for each (WorkflowImport). A bare workflow's YAML, as `fleet
// workflow show` prints it, imports as an export without agents or triggers.
// A workflow that a stage starts is not in the export, only its name: the fleet
// must have it already.

// WorkflowExportKind is the kind of a workflow export file.
const WorkflowExportKind = "fleet-workflow"

// WorkflowExportVersion is the version of the export file this fleet writes
// and reads.
const WorkflowExportVersion = 1

// MaxWorkflowExportBytes bounds a file read as a workflow export.
const MaxWorkflowExportBytes = 4 << 20

// WorkflowExport is a workflow export file. Its triggers start the workflow:
// their Workflow and AgentNames are empty.
type WorkflowExport struct {
	Kind     string    `yaml:"kind"`
	Version  int       `yaml:"version"`
	Workflow Workflow  `yaml:"workflow"`
	Agents   []Agent   `yaml:"agents,omitempty"`
	Triggers []Trigger `yaml:"triggers,omitempty"`
}

// UsedAgents are the names of the agents the workflow's stages run, sorted.
func (w Workflow) UsedAgents() []string {
	set := map[string]bool{}
	for _, st := range w.Stages {
		if !st.Agentless() {
			set[st.Agent] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// ExportWorkflow is the export of the workflow named name: the agents its
// stages run, in the fleet's order, and the triggers that start it.
func ExportWorkflow(s FleetSettings, name string) (WorkflowExport, error) {
	w, ok := FindWorkflow(s.Workflows, name)
	if !ok {
		return WorkflowExport{}, fmt.Errorf("workflow %q not found", name)
	}
	x := WorkflowExport{Kind: WorkflowExportKind, Version: WorkflowExportVersion, Workflow: w.Clone()}
	used := w.UsedAgents()
	for _, a := range s.Agents {
		if slices.Contains(used, a.Name) {
			x.Agents = append(x.Agents, a)
		}
	}
	for _, t := range s.Triggers {
		if t.Workflow == name {
			t.Workflow, t.AgentNames = "", nil
			x.Triggers = append(x.Triggers, t)
		}
	}
	return x, nil
}

// YAML is the export as its file holds it.
func (x WorkflowExport) YAML() ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# Fleet workflow %s, the agents it runs and the triggers that start it.\n", strconv.Quote(x.Workflow.Name))
	buf.WriteString("# Import it in fleet gui (Automation, Workflows, Import) or with: fleet workflow import <fleet> <file>\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(x); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// exportKind is the kind a YAML document says it is, "" when it says none.
func exportKind(data []byte) string {
	var head struct {
		Kind string `yaml:"kind"`
	}
	if yaml.Unmarshal(data, &head) != nil {
		return ""
	}
	return head.Kind
}

// errIsExport is what reading an export as a bare workflow says.
var errIsExport = fmt.Errorf("this is a workflow export, with the agents and triggers of its workflow: import it with fleet workflow import, or Import in fleet gui's Automation")

// ParseWorkflowExport reads a workflow export, or a bare workflow's YAML as
// an export without agents or triggers. Its triggers come normalized; its
// agents as the file has them, since an agent's default command is its
// fleet's (PlanWorkflowImport).
func ParseWorkflowExport(data []byte) (WorkflowExport, error) {
	if len(data) > MaxWorkflowExportBytes {
		return WorkflowExport{}, fmt.Errorf("the file is larger than %d MiB", MaxWorkflowExportBytes>>20)
	}
	var x WorkflowExport
	switch kind := exportKind(data); kind {
	case "":
		w, err := ParseWorkflow(data)
		if err != nil {
			return WorkflowExport{}, err
		}
		x = WorkflowExport{Kind: WorkflowExportKind, Version: WorkflowExportVersion, Workflow: w}
	case WorkflowExportKind:
		d := yaml.NewDecoder(bytes.NewReader(data))
		d.KnownFields(true)
		if err := d.Decode(&x); err != nil {
			return WorkflowExport{}, err
		}
		if err := d.Decode(new(any)); err != io.EOF {
			return WorkflowExport{}, fmt.Errorf("expected one YAML document")
		}
		if x.Version != WorkflowExportVersion {
			return WorkflowExport{}, fmt.Errorf("this is a version %d workflow export; this fleet reads version %d", x.Version, WorkflowExportVersion)
		}
	default:
		return WorkflowExport{}, fmt.Errorf("this is a %q file, not a workflow (%s)", kind, WorkflowExportKind)
	}
	return x, x.check()
}

// check refuses an export that no fleet could import: a workflow that is not
// valid with agents of the names its stages give, an agent or trigger that is
// not, or two of one name.
func (x *WorkflowExport) check() error {
	placeholders := make([]Agent, 0, len(x.Workflow.Stages))
	for _, name := range x.Workflow.UsedAgents() {
		placeholders = append(placeholders, Agent{Name: name})
	}
	if err := x.Workflow.Validate(placeholders); err != nil {
		return fmt.Errorf("workflow %q: %w", x.Workflow.Name, err)
	}
	if len(x.Agents) > maxAutomationListLen || len(x.Triggers) > maxAutomationListLen {
		return fmt.Errorf("too many agents or triggers (max %d of each)", maxAutomationListLen)
	}
	if _, err := (FleetSettings{}).NormalizeAgents(x.Agents); err != nil {
		return err
	}
	seen := map[string]bool{}
	only := Workflow{Name: x.Workflow.Name}
	for i, t := range x.Triggers {
		t.Workflow, t.AgentNames = x.Workflow.Name, nil
		norm, err := NormalizeTrigger(t, nil, only)
		if err != nil {
			return err
		}
		if seen[norm.Name] {
			return fmt.Errorf("duplicate trigger name %q", norm.Name)
		}
		seen[norm.Name] = true
		norm.Workflow, norm.AgentNames = "", nil
		x.Triggers[i] = norm
	}
	return nil
}

// A WorkflowImportPlan is what importing an export into a fleet does unless
// the user chooses otherwise, and what the fleet has already.
type WorkflowImportPlan struct {
	// Taken says the fleet has a workflow of the export's name.
	Taken    bool
	Agents   []AgentImport
	Triggers []TriggerImport
}

// An AgentImport is one agent the export's stages run.
type AgentImport struct {
	// Name is the agent's name in the export: what its stages say.
	Name string
	// Agent is the export's definition, as the fleet would add it; nil when
	// the export has none, as a bare workflow has none.
	Agent *Agent
	// Stages are the stages it runs, sorted.
	Stages []string
	// Same is the fleet's agent with the export's definition: the one of the
	// same name when it is the same.
	Same string
	// Named says the fleet has an agent of this name.
	Named bool
	// Differs is what that agent of the fleet has otherwise, when it is not
	// Same: "command", "system prompt" or "where it runs".
	Differs []string
	// Choice is the default: Same, or else the fleet's agent of this name, or
	// else the export's agent, added. Empty when there is none of them.
	Choice AgentChoice
}

// A TriggerImport is one trigger of the export.
type TriggerImport struct {
	// Trigger is the export's, as the fleet would add it, but for what it
	// starts: the imported workflow.
	Trigger Trigger
	// Same is the fleet's trigger that fires on what it fires on, with its
	// prompt: the one of the same name when it is the same.
	Same string
	// Taken says another trigger of the fleet has its name.
	Taken bool
	// Choice is the default: not added when the fleet has it already or its
	// name is taken; otherwise added, paused when it is in the export, or
	// when it is a bash trigger, whose script would run on the daemon's host.
	Choice TriggerChoice
}

// An AgentChoice says which agent runs the stages of one of the export's
// agents: Use, an agent of the fleet, or the export's, added as Create.
type AgentChoice struct {
	Use    string `json:"use,omitempty"`
	Create string `json:"create,omitempty"`
}

// A TriggerChoice says whether one of the export's triggers is added, under
// which name (its own when empty) and whether paused.
type TriggerChoice struct {
	Add    bool   `json:"add"`
	Name   string `json:"name,omitempty"`
	Paused bool   `json:"paused,omitempty"`
}

// A WorkflowImport is what the user chose. Name is the workflow's in the
// fleet, the export's when empty; Replace replaces a stored workflow of that
// name. Agents and triggers are keyed by their names in the export; one left
// out takes the plan's choice.
type WorkflowImport struct {
	Name     string                   `json:"name,omitempty"`
	Replace  bool                     `json:"replace,omitempty"`
	Agents   map[string]AgentChoice   `json:"agents,omitempty"`
	Triggers map[string]TriggerChoice `json:"triggers,omitempty"`
}

// PlanWorkflowImport says what importing x into a fleet of settings s does by
// default. Agents come in the export's order, then those its stages run that
// it does not define, sorted.
func PlanWorkflowImport(s FleetSettings, x WorkflowExport) (WorkflowImportPlan, error) {
	var p WorkflowImportPlan
	_, p.Taken = FindWorkflow(s.Workflows, x.Workflow.Name)
	stages := map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(x.Workflow.Stages)) {
		if st := x.Workflow.Stages[id]; !st.Agentless() {
			stages[st.Agent] = append(stages[st.Agent], id)
		}
	}
	planned := map[string]bool{}
	for _, a := range x.Agents {
		if stages[a.Name] == nil || planned[a.Name] {
			continue
		}
		norm, err := s.NormalizeAgent(a)
		if err != nil {
			return p, err
		}
		planned[a.Name] = true
		p.Agents = append(p.Agents, planAgent(s, a.Name, &norm, stages[a.Name]))
	}
	for _, name := range slices.Sorted(maps.Keys(stages)) {
		if !planned[name] {
			p.Agents = append(p.Agents, planAgent(s, name, nil, stages[name]))
		}
	}
	for _, t := range x.Triggers {
		ti := TriggerImport{Trigger: t, Same: sameTrigger(s.Triggers, t, "")}
		_, named := FindTrigger(s.Triggers, t.Name)
		ti.Taken = named && ti.Same != t.Name
		if ti.Same == "" && !ti.Taken {
			ti.Choice = TriggerChoice{Add: true, Paused: t.Disabled || t.Type == TriggerBash}
		}
		p.Triggers = append(p.Triggers, ti)
	}
	return p, nil
}

func planAgent(s FleetSettings, name string, def *Agent, stages []string) AgentImport {
	ai := AgentImport{Name: name, Agent: def, Stages: stages}
	mine, named := FindAgent(s.Agents, name)
	ai.Named = named
	if def != nil {
		if named && sameAgent(mine, *def) {
			ai.Same = name
		} else if i := slices.IndexFunc(s.Agents, func(a Agent) bool { return sameAgent(a, *def) }); i >= 0 {
			ai.Same = s.Agents[i].Name
		}
		if named && ai.Same != name {
			ai.Differs = agentDifferences(mine, *def)
		}
	}
	switch {
	case ai.Same != "":
		ai.Choice.Use = ai.Same
	case named:
		ai.Choice.Use = name
	case def != nil:
		ai.Choice.Create = name
	}
	return ai
}

// sameAgent says whether two agents run the same command with the same
// system prompt in the same place, whatever their names.
func sameAgent(a, b Agent) bool {
	return len(agentDifferences(a, b)) == 0
}

func agentDifferences(a, b Agent) []string {
	var out []string
	if a.Command != b.Command {
		out = append(out, "command")
	}
	if a.SystemPrompt != b.SystemPrompt {
		out = append(out, "system prompt")
	}
	if a.DeployTarget() != b.DeployTarget() {
		out = append(out, "where it runs")
	}
	return out
}

// sameTrigger is the trigger of triggers that fires on what t fires on, with
// its prompt, and, when workflow is not empty, starts that workflow: the one
// of t's name when it is one of them. Names, paused states and, without a
// workflow, what they start do not count.
func sameTrigger(triggers []Trigger, t Trigger, workflow string) string {
	match := func(o Trigger) bool {
		if workflow != "" && (o.Workflow != workflow || len(o.AgentNames) > 0) {
			return false
		}
		return o.Type == t.Type && o.Prompt == t.Prompt && o.Cron == t.Cron && o.Script == t.Script &&
			o.WebhookName == t.WebhookName && o.FilterType == t.FilterType && o.Regex == t.Regex &&
			o.JSONPath == t.JSONPath && o.JSONValue == t.JSONValue
	}
	if o, ok := FindTrigger(triggers, t.Name); ok && match(o) {
		return o.Name
	}
	if i := slices.IndexFunc(triggers, match); i >= 0 {
		return triggers[i].Name
	}
	return ""
}

// A WorkflowImportResult says what an import did.
type WorkflowImportResult struct {
	Workflow string            `json:"workflow"`
	Replaced bool              `json:"replaced"`
	Agents   []ImportedAgent   `json:"agents"`
	Triggers []ImportedTrigger `json:"triggers"`
}

// An ImportedAgent is one of the export's agents: As runs its stages, the
// export's agent added under that name when Added. Differs is what the
// fleet's agent of its name, chosen to run them, has otherwise.
type ImportedAgent struct {
	Name    string   `json:"name"`
	As      string   `json:"as"`
	Added   bool     `json:"added"`
	Differs []string `json:"differs,omitempty"`
}

// An ImportedTrigger is one of the export's triggers: added as As, or not.
// Same is the fleet's trigger that fires as it does, with its prompt, and
// StartsIt says that one starts the workflow; Taken, that the fleet has
// another trigger of its name.
type ImportedTrigger struct {
	Name     string `json:"name"`
	As       string `json:"as,omitempty"`
	Added    bool   `json:"added"`
	Paused   bool   `json:"paused,omitempty"`
	Same     string `json:"same,omitempty"`
	StartsIt bool   `json:"startsIt,omitempty"`
	Taken    bool   `json:"taken,omitempty"`
}

// ImportWorkflow imports x into a fleet of settings s, as c chooses and the
// plan otherwise, in one change: the agents to add, the workflow, then its
// triggers. It never adds a trigger that the fleet has already, one that
// fires the same way, with the same prompt, and starts the workflow.
func ImportWorkflow(s FleetSettings, x WorkflowExport, c WorkflowImport) (FleetSettings, WorkflowImportResult, error) {
	plan, err := PlanWorkflowImport(s, x)
	if err != nil {
		return s, WorkflowImportResult{}, err
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = x.Workflow.Name
	}
	res := WorkflowImportResult{Workflow: name}
	if _, exists := FindWorkflow(s.Workflows, name); exists {
		if !c.Replace {
			return s, res, fmt.Errorf("workflow %q already exists: import it under another name, or replace it", name)
		}
		res.Replaced = true
	}
	if err := unknownChoices(plan, c); err != nil {
		return s, res, err
	}

	runBy := map[string]string{}
	for _, ai := range plan.Agents {
		ch, ok := c.Agents[ai.Name]
		if !ok {
			ch = ai.Choice
		}
		ch.Use, ch.Create = strings.TrimSpace(ch.Use), strings.TrimSpace(ch.Create)
		switch {
		case ch.Use != "" && ch.Create != "":
			return s, res, fmt.Errorf("agent %q: use one of the fleet's agents or add the file's, not both", ai.Name)
		case ch.Use != "":
			if _, ok := FindAgent(s.Agents, ch.Use); !ok {
				return s, res, fmt.Errorf("agent %q, chosen to run %s, not found", ch.Use, strings.Join(ai.Stages, ", "))
			}
			runBy[ai.Name] = ch.Use
			got := ImportedAgent{Name: ai.Name, As: ch.Use}
			if ch.Use == ai.Name {
				got.Differs = ai.Differs
			}
			res.Agents = append(res.Agents, got)
		case ch.Create != "":
			if ai.Agent == nil {
				return s, res, fmt.Errorf("the file does not define agent %q: choose one of the fleet's agents to run %s", ai.Name, strings.Join(ai.Stages, ", "))
			}
			a := *ai.Agent
			a.Name = ch.Create
			if s, err = AddAgent(s, a); err != nil {
				return s, res, err
			}
			runBy[ai.Name] = ch.Create
			res.Agents = append(res.Agents, ImportedAgent{Name: ai.Name, As: ch.Create, Added: true})
		default:
			return s, res, fmt.Errorf("the file does not define agent %q, which runs %s, and the fleet has none of that name: choose one of the fleet's agents", ai.Name, strings.Join(ai.Stages, ", "))
		}
	}

	w := x.Workflow.Clone()
	w.Name = name
	for id, st := range w.Stages {
		if !st.Agentless() {
			st.Agent = runBy[st.Agent]
			w.Stages[id] = st
		}
		// One that starts itself still does under its new name.
		if st.Start != nil && st.Start.Workflow == x.Workflow.Name {
			st.Start.Workflow = name
		}
	}
	if s, err = UpsertWorkflow(s, w); err != nil {
		return s, res, err
	}

	for _, ti := range plan.Triggers {
		ch, ok := c.Triggers[ti.Trigger.Name]
		if !ok {
			ch = ti.Choice
		}
		t := ti.Trigger
		got := ImportedTrigger{Name: t.Name, Taken: ti.Taken}
		if !ch.Add {
			if o, ok := FindTrigger(s.Triggers, ti.Same); ok {
				got.Same, got.StartsIt = o.Name, o.Workflow == name && len(o.AgentNames) == 0
			}
			res.Triggers = append(res.Triggers, got)
			continue
		}
		if n := strings.TrimSpace(ch.Name); n != "" {
			t.Name = n
		}
		t.Workflow, t.AgentNames, t.Disabled = name, nil, ch.Paused
		if got.Same = sameTrigger(s.Triggers, t, name); got.Same != "" {
			got.StartsIt = true
			res.Triggers = append(res.Triggers, got)
			continue
		}
		if s, err = AddTrigger(s, t); err != nil {
			return s, res, err
		}
		got.As, got.Added, got.Paused = t.Name, true, t.Disabled
		res.Triggers = append(res.Triggers, got)
	}
	return s, res, nil
}

// unknownChoices refuses a choice for an agent or trigger the plan has not:
// a name mistyped, or the file changed since it was read.
func unknownChoices(p WorkflowImportPlan, c WorkflowImport) error {
	for _, name := range slices.Sorted(maps.Keys(c.Agents)) {
		if !slices.ContainsFunc(p.Agents, func(a AgentImport) bool { return a.Name == name }) {
			return fmt.Errorf("the workflow runs no agent %q", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Triggers)) {
		if !slices.ContainsFunc(p.Triggers, func(t TriggerImport) bool { return t.Trigger.Name == name }) {
			return fmt.Errorf("the file has no trigger %q", name)
		}
	}
	return nil
}

// Lines say what the import did, a line each for the workflow, its agents and
// its triggers.
func (r WorkflowImportResult) Lines() []string {
	verb := "added"
	if r.Replaced {
		verb = "replaced"
	}
	out := []string{fmt.Sprintf("workflow %s: %s", r.Workflow, verb)}
	for _, a := range r.Agents {
		switch {
		case a.Added && a.As == a.Name:
			out = append(out, fmt.Sprintf("agent %s: added", a.Name))
		case a.Added:
			out = append(out, fmt.Sprintf("agent %s: added as %s", a.Name, a.As))
		case len(a.Differs) > 0:
			out = append(out, fmt.Sprintf("agent %s: runs as the fleet's %s, whose %s differs", a.Name, a.As, strings.Join(a.Differs, " and ")))
		default:
			out = append(out, fmt.Sprintf("agent %s: runs as the fleet's %s", a.Name, a.As))
		}
	}
	for _, t := range r.Triggers {
		line := fmt.Sprintf("trigger %s: ", t.Name)
		switch {
		case t.StartsIt:
			line += fmt.Sprintf("not added, the fleet's %s starts it already", t.Same)
		case !t.Added && t.Same != "":
			line += fmt.Sprintf("not added, the fleet's %s is the same", t.Same)
		case !t.Added && t.Taken:
			line += "not added, the fleet has another trigger of this name"
		case !t.Added:
			line += "not added"
		default:
			line += "added"
			if t.As != t.Name {
				line += " as " + t.As
			}
			if t.Paused {
				line += ", paused"
			}
		}
		out = append(out, line)
	}
	return out
}
