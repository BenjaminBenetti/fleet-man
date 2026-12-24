package fleet

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// A stage's named inputs are its forward edges, and so is a decision's way to
// the stage a case names. Returns, a decision's or a stage's way back, are the
// only cycles. Stages start when their inputs are there: the entry stage, and
// those that only read the trigger payload, start with the run. A stage
// decisions lead to waits for them, and runs when one of them chooses it. A
// stage that reads the results of stages is skipped when all of them were;
// one that reads several branches runs with the results of those that ran.
type Workflow struct {
	Name       string                      `json:"name" yaml:"name"`
	EntryStage string                      `json:"entry_stage" yaml:"entry_stage"`
	Stages     map[string]WorkflowStage    `json:"stages" yaml:"stages"`
	Decisions  map[string]WorkflowDecision `json:"decisions,omitempty" yaml:"decisions,omitempty"`
	// InstancePerStage gives each visit of a stage an instance of its own,
	// created for it and destroyed once it is over. Unset, the default, a run
	// creates one instance and runs every stage there, each in a tmux session
	// of its own, so they share its workspace; agents that run somewhere else
	// (another backend or cluster) share one instance there.
	InstancePerStage bool `json:"instance_per_stage,omitempty" yaml:"instance_per_stage,omitempty"`
	// MemoryLimitGB caps what this workflow's own runs use together: while
	// the instances of its active runs use more memory than this, a stage
	// that needs a new instance, a run's first one too, waits until they use
	// less. Zero, the default, sets no limit.
	MemoryLimitGB float64 `json:"memory_limit_gb,omitempty" yaml:"memory_limit_gb,omitempty"`
	// StageTimeoutMinutes is how long each stage of a run may take, from when
	// it starts, before the run fails. Zero, the default, takes the daemon's
	// default, DefaultWorkflowStageTimeout.
	StageTimeoutMinutes int `json:"stage_timeout_minutes,omitempty" yaml:"stage_timeout_minutes,omitempty"`
	// Returns is what a run ends with as its result: for each name, the result
	// of a stage or the trigger payload, as in a stage's inputs. A stage that
	// did not run is left out. Empty, the default, the result is that of the
	// stage that ended the run.
	Returns map[string]string `json:"returns,omitempty" yaml:"returns,omitempty"`
}

// MaxWorkflowMemoryLimitGB is the largest memory limit a workflow takes.
const MaxWorkflowMemoryLimitGB = 1 << 16

// DefaultWorkflowStageTimeout is how long a stage may take when its workflow
// sets no stage timeout. An agent's work can take hours.
const DefaultWorkflowStageTimeout = 12 * time.Hour

// MaxWorkflowStageTimeoutMinutes is the longest stage timeout a workflow
// takes: 30 days.
const MaxWorkflowStageTimeoutMinutes = 30 * 24 * 60

var stageTimeoutText = regexp.MustCompile(`^(?:(\d+)\s*h)?\s*(?:(\d+)\s*m?)?$`)

// ParseStageTimeout reads a stage timeout as typed: "12h", "90m", "1h30m",
// or a number of minutes. Blank or 0 is the default.
func ParseStageTimeout(text string) (int, error) {
	t := strings.ToLower(strings.TrimSpace(text))
	m := stageTimeoutText.FindStringSubmatch(t)
	bad := fmt.Errorf("enter a time such as 12h, 90m or 1h30m, up to %s (blank for the default, %s)", FormatTimeout(MaxWorkflowStageTimeoutMinutes*time.Minute), FormatTimeout(DefaultWorkflowStageTimeout))
	if m == nil || t != "" && m[1] == "" && m[2] == "" {
		return 0, bad
	}
	minutes := 0
	for i, unit := range []int{60, 1} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil || n > MaxWorkflowStageTimeoutMinutes {
			return 0, bad
		}
		minutes += n * unit
	}
	if minutes > MaxWorkflowStageTimeoutMinutes {
		return 0, bad
	}
	return minutes, nil
}

// FormatTimeout writes a timeout the way ParseStageTimeout reads it: 12h,
// 1h30m, 45m.
func FormatTimeout(d time.Duration) string {
	s := d.Round(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

type WorkflowStage struct {
	// Agent runs the stage; empty for a notify or start stage.
	Agent string `json:"agent,omitempty" yaml:"agent,omitempty"`
	// Prompt is this stage's own instructions, added to the task of each of its
	// visits. It is the workflow's, not the agent's: two stages run by one agent
	// may say different things, and the agent's system prompt stays as it is.
	Prompt       string                   `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Inputs       map[string]string        `json:"inputs" yaml:"inputs"`
	ReturnInputs map[string]string        `json:"return_inputs,omitempty" yaml:"return_inputs,omitempty"`
	SwitchOn     string                   `json:"switch_on,omitempty" yaml:"switch_on,omitempty"`
	Routes       map[string]WorkflowRoute `json:"routes,omitempty" yaml:"routes,omitempty"`
	// Notify makes it a notify stage, which tells the user instead of running
	// an agent (workflow_notify.go).
	Notify *WorkflowNotify `json:"notify,omitempty" yaml:"notify,omitempty"`
	// Start makes it a start stage, which starts another workflow instead of
	// running an agent (workflow_start.go).
	Start *WorkflowStart `json:"start,omitempty" yaml:"start,omitempty"`
	// Back sends the run back every time the stage is done.
	Back *WorkflowBack `json:"back,omitempty" yaml:"back,omitempty"`
}

// A WorkflowBack is a stage's way back: each time the stage is done, the run
// goes back to To, an earlier stage or the stage itself, for another round,
// with the stage's result as feedback. A stage a decision leads to goes back
// only when it is chosen, so the loop ends when the decision chooses
// otherwise. After MaxReturns returns, OnLimit: the run ends with that
// outcome or, with "continue", goes on past the stage.
type WorkflowBack struct {
	To         string      `json:"to" yaml:"to"`
	MaxReturns ReturnLimit `json:"max_returns" yaml:"max_returns"`
	OnLimit    string      `json:"on_limit" yaml:"on_limit"`
}

// BackContinue is the on_limit of a way back that lets the run go on once it
// went back as often as it may.
const BackContinue = "continue"

type WorkflowRoute struct {
	Finish     string      `json:"finish,omitempty" yaml:"finish,omitempty"`
	ReturnTo   string      `json:"return_to,omitempty" yaml:"return_to,omitempty"`
	MaxReturns ReturnLimit `json:"max_returns,omitempty" yaml:"max_returns,omitempty"`
	OnLimit    string      `json:"on_limit,omitempty" yaml:"on_limit,omitempty"`
}

// A WorkflowDecision routes a run on one string field of a stage's result:
// each visit of that stage takes exactly one of its cases. The agent of that
// stage is told the cases, what each means and what each does.
type WorkflowDecision struct {
	// From is the stage whose result decides.
	From string `json:"from" yaml:"from"`
	// Field is the path of the string field in that result, like next_step or
	// triage.next_step.
	Field string                  `json:"field" yaml:"field"`
	Cases map[string]WorkflowCase `json:"cases" yaml:"cases"`
}

// A WorkflowCase does exactly one thing: runs the stage To, finishes the run,
// or sends it back to an earlier stage a bounded number of times.
type WorkflowCase struct {
	// Meaning tells the deciding agent when to choose this case.
	Meaning    string      `json:"meaning,omitempty" yaml:"meaning,omitempty"`
	To         string      `json:"to,omitempty" yaml:"to,omitempty"`
	Finish     string      `json:"finish,omitempty" yaml:"finish,omitempty"`
	ReturnTo   string      `json:"return_to,omitempty" yaml:"return_to,omitempty"`
	MaxReturns ReturnLimit `json:"max_returns,omitempty" yaml:"max_returns,omitempty"`
	OnLimit    string      `json:"on_limit,omitempty" yaml:"on_limit,omitempty"`
}

// Bounds on what a launch carries. tmux refuses a session command of more than
// about 16 KiB, which holds the agent's system prompt as well.
const (
	MaxStagePromptLen = 8 << 10
	MaxCaseMeaningLen = 1 << 10
	MaxCaseValueLen   = 64
	MaxDecisionCases  = 16
)

type ReturnLimit int32

// yaml.v3 truncates floating point scalars when decoding directly to an integer.
func (l *ReturnLimit) UnmarshalYAML(node *yaml.Node) error {
	if node.ShortTag() != "!!int" {
		return fmt.Errorf("max_returns must be an integer (line %d)", node.Line)
	}
	var n int32
	if err := node.Decode(&n); err != nil {
		return err
	}
	*l = ReturnLimit(n)
	return nil
}

func ParseWorkflow(data []byte) (Workflow, error) {
	var w Workflow
	if exportKind(data) == WorkflowExportKind {
		return w, errIsExport
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&w); err != nil {
		return w, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return w, fmt.Errorf("expected one YAML document")
	}
	return w, nil
}

var workflowID = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]*$")
var switchPath = regexp.MustCompile(`^output(\.[A-Za-z_][A-Za-z0-9_-]*)+$`)

// WorkflowSource decodes an entire published output reference in the given scope.
func WorkflowSource(ref, scope string) (string, bool) {
	p := strings.Split(ref, ".")
	if len(p) != 3 || p[0] != scope || !workflowID.MatchString(p[1]) || p[2] != "output" {
		return "", false
	}
	return p[1], true
}

// Ancestors follows the current-submission edges, including the stage itself
// and, for a stage decisions lead to, the stages that decide.
func (w Workflow) Ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, ref := range w.Stages[id].Inputs {
			if src, ok := WorkflowSource(ref, "stages"); ok {
				visit(src)
			}
		}
		for _, g := range w.Guards(id) {
			visit(w.Decisions[g.Decision].From)
		}
	}
	visit(id)
	return seen
}

// DecisionAfter is the decision that reads a stage's result.
func (w Workflow) DecisionAfter(stage string) (string, WorkflowDecision, bool) {
	for _, id := range slices.Sorted(maps.Keys(w.Decisions)) {
		if d := w.Decisions[id]; d.From == stage {
			return id, d, true
		}
	}
	return "", WorkflowDecision{}, false
}

// A WorkflowGuard is a decision whose cases lead to a stage, and those cases.
type WorkflowGuard struct {
	Decision string
	Cases    []string
}

// Guards are the decisions whose cases lead to a stage, sorted, each with
// those cases, sorted. The stage runs when one of them chooses it.
func (w Workflow) Guards(stage string) []WorkflowGuard {
	var out []WorkflowGuard
	for _, id := range slices.Sorted(maps.Keys(w.Decisions)) {
		var cases []string
		for _, value := range slices.Sorted(maps.Keys(w.Decisions[id].Cases)) {
			if w.Decisions[id].Cases[value].To == stage {
				cases = append(cases, value)
			}
		}
		if len(cases) > 0 {
			out = append(out, WorkflowGuard{id, cases})
		}
	}
	return out
}

var decisionField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*)*$`)

func (w Workflow) Validate(agents []Agent) error {
	if strings.TrimSpace(w.Name) == "" || w.Name != strings.TrimSpace(w.Name) {
		return fmt.Errorf("workflow needs a nonblank, trimmed name")
	}
	if len(w.Stages) > maxAutomationListLen {
		return fmt.Errorf("too many stages")
	}
	if len(w.Decisions) > maxAutomationListLen {
		return fmt.Errorf("too many decisions")
	}
	if _, ok := w.Stages[w.EntryStage]; !ok {
		return fmt.Errorf("unknown entry_stage %q", w.EntryStage)
	}
	if l := w.MemoryLimitGB; math.IsNaN(l) || l < 0 || l > MaxWorkflowMemoryLimitGB {
		return fmt.Errorf("memory_limit_gb must be from 0 (no limit) to %d", MaxWorkflowMemoryLimitGB)
	}
	if m := w.StageTimeoutMinutes; m < 0 || m > MaxWorkflowStageTimeoutMinutes {
		return fmt.Errorf("stage_timeout_minutes must be from 0 (the default, %s) to %d (30 days)", FormatTimeout(DefaultWorkflowStageTimeout), MaxWorkflowStageTimeoutMinutes)
	}
	// The decision edges count as dependencies below: check their ends first.
	for _, id := range slices.Sorted(maps.Keys(w.Decisions)) {
		d := w.Decisions[id]
		if !workflowID.MatchString(id) {
			return fmt.Errorf("invalid decision id %q", id)
		}
		if _, clash := w.Stages[id]; clash {
			return fmt.Errorf("decision %s has the id of a stage: give it another", id)
		}
		if _, ok := w.Stages[d.From]; !ok {
			return fmt.Errorf("decision %s: unknown stage %q to decide on", id, d.From)
		}
		for _, value := range slices.Sorted(maps.Keys(d.Cases)) {
			to := d.Cases[value].To
			if to == "" {
				continue
			}
			if _, ok := w.Stages[to]; !ok {
				return fmt.Errorf("decision %s case %s: unknown stage %q", id, value, to)
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(w.Returns)) {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("returns: empty name")
		}
		ref := w.Returns[k]
		if ref == "run.trigger_payload" {
			continue
		}
		src, ok := WorkflowSource(ref, "stages")
		if _, exists := w.Stages[src]; !ok || !exists {
			return fmt.Errorf("returns %s: invalid source %q", k, ref)
		}
	}
	feeds := returnFeeds{}
	for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
		st := w.Stages[id]
		if !workflowID.MatchString(id) {
			return fmt.Errorf("invalid stage id %q", id)
		}
		if st.Start != nil {
			if err := validateStart(id, st); err != nil {
				return err
			}
		} else if st.Notify != nil {
			if err := validateNotify(id, st); err != nil {
				return err
			}
		} else if _, ok := FindAgent(agents, st.Agent); !ok {
			return fmt.Errorf("stage %s: unknown agent %q", id, st.Agent)
		}
		if len(st.Prompt) > MaxStagePromptLen {
			return fmt.Errorf("stage %s: instructions are %d bytes, more than %d", id, len(st.Prompt), MaxStagePromptLen)
		}
		connected := id == w.EntryStage || len(w.Guards(id)) > 0
		for k, ref := range st.Inputs {
			connected = true
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("stage %s: empty input name", id)
			}
			if ref == "run.trigger_payload" {
				continue
			}
			src, ok := WorkflowSource(ref, "stages")
			if _, exists := w.Stages[src]; !ok || !exists {
				return fmt.Errorf("stage %s input %s: invalid source %q", id, k, ref)
			}
			if id == w.EntryStage {
				return fmt.Errorf("entry stage %s depends on %s", id, src)
			}
			if w.Ancestors(src)[id] {
				return fmt.Errorf("cycle between stages %s and %s", src, id)
			}
		}
		if !connected {
			return fmt.Errorf("stage %s has no inputs: let it read another stage's result or the trigger payload", id)
		}
		for k, ref := range st.ReturnInputs {
			if _, dup := st.Inputs[k]; dup || strings.TrimSpace(k) == "" {
				return fmt.Errorf("stage %s: empty or overlapping return input %q", id, k)
			}
			src, ok := WorkflowSource(ref, "previous")
			if _, exists := w.Stages[src]; !ok || !exists {
				return fmt.Errorf("stage %s return input %s: invalid source %q", id, k, ref)
			}
		}
		if b := st.Back; b != nil {
			if _, ok := w.Stages[b.To]; !ok || !w.Ancestors(id)[b.To] {
				return fmt.Errorf("stage %s goes back to %q, which is not %s or a stage before it", id, b.To, id)
			}
			if b.MaxReturns <= 0 || !workflowOutcome(b.OnLimit) && b.OnLimit != BackContinue {
				return fmt.Errorf("stage %s: its way back to %s needs a positive max_returns, and an outcome or continue for on_limit", id, b.To)
			}
			if st.SwitchOn != "" || len(st.Routes) > 0 {
				return fmt.Errorf("stage %s goes back to %s every time, so its routes would never be read", id, b.To)
			}
			feeds.add(b.To, w.Ancestors(id))
		}
		if st.SwitchOn == "" && len(st.Routes) == 0 {
			continue
		}
		if !switchPath.MatchString(st.SwitchOn) || len(st.Routes) == 0 {
			return fmt.Errorf("stage %s requires switch_on: output.<field> and routes", id)
		}
		anc := w.Ancestors(id)
		for key, r := range st.Routes {
			if key == "" {
				return fmt.Errorf("stage %s: empty switch case", id)
			}
			if r.Finish != "" {
				if !workflowOutcome(r.Finish) || r.ReturnTo != "" || r.MaxReturns != 0 || r.OnLimit != "" {
					return fmt.Errorf("stage %s: invalid finish route %s", id, key)
				}
				continue
			}
			if !anc[r.ReturnTo] || id == r.ReturnTo || r.MaxReturns <= 0 || !workflowOutcome(r.OnLimit) {
				return fmt.Errorf("stage %s: invalid bounded return route %s", id, key)
			}
			feeds.add(r.ReturnTo, anc)
		}
	}
	if err := w.validateDecisions(feeds); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
		st := w.Stages[id]
		if len(st.ReturnInputs) == 0 {
			continue
		}
		before, returned := feeds[id]
		if !returned {
			return fmt.Errorf("stage %s declares return_inputs without a return route", id)
		}
		for _, k := range slices.Sorted(maps.Keys(st.ReturnInputs)) {
			if src, _ := WorkflowSource(st.ReturnInputs[k], "previous"); !before[src] {
				return fmt.Errorf("stage %s return input %s: no return to %s comes after %s, so it would never be set", id, k, id, src)
			}
		}
	}
	return nil
}

// returnFeeds maps each stage a return goes back to onto the stages whose
// results one of those returns can hand it: those that run before the stage
// that decides it. A return hands over what ran in its round; a return input
// whose stage did not is left out of that return.
type returnFeeds map[string]map[string]bool

func (f returnFeeds) add(target string, before map[string]bool) {
	if f[target] == nil {
		f[target] = map[string]bool{}
	}
	maps.Copy(f[target], before)
}

func (w Workflow) validateDecisions(feeds returnFeeds) error {
	decided := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(w.Decisions)) {
		d := w.Decisions[id]
		if other, ok := decided[d.From]; ok {
			return fmt.Errorf("decisions %s and %s both decide on %s: give it one decision with more cases", other, id, d.From)
		}
		decided[d.From] = id
		if w.Stages[d.From].Notify != nil {
			return fmt.Errorf("decision %s decides on %s, a notify stage: its result is only what it said", id, d.From)
		}
		if start := w.Stages[d.From].Start; start != nil && !start.Wait {
			return fmt.Errorf("decision %s decides on %s, a start stage that does not wait: its result is only which run it started", id, d.From)
		}
		if b := w.Stages[d.From].Back; b != nil {
			return fmt.Errorf("stage %s goes back to %s every time, so decision %s on its result would never be read: make the way back a case of %s", d.From, b.To, id, id)
		}
		if st := w.Stages[d.From]; st.SwitchOn != "" || len(st.Routes) > 0 {
			return fmt.Errorf("stage %s has switch_on routes and decision %s: move its routes into the decision's cases", d.From, id)
		}
		if !decisionField.MatchString(d.Field) {
			return fmt.Errorf("decision %s: field %q must name a field of %s's result, like next_step", id, d.Field, d.From)
		}
		if len(d.Cases) == 0 {
			return fmt.Errorf("decision %s needs at least one case", id)
		}
		if len(d.Cases) > MaxDecisionCases {
			return fmt.Errorf("decision %s has %d cases, more than %d", id, len(d.Cases), MaxDecisionCases)
		}
		anc := w.Ancestors(d.From)
		for _, value := range slices.Sorted(maps.Keys(d.Cases)) {
			c := d.Cases[value]
			if err := caseValueError(value); err != "" {
				return fmt.Errorf("decision %s: case %q %s", id, value, err)
			}
			if len(c.Meaning) > MaxCaseMeaningLen {
				return fmt.Errorf("decision %s case %s: meaning is %d bytes, more than %d", id, value, len(c.Meaning), MaxCaseMeaningLen)
			}
			actions := 0
			for _, set := range []bool{c.To != "", c.Finish != "", c.ReturnTo != ""} {
				if set {
					actions++
				}
			}
			if actions != 1 {
				return fmt.Errorf("decision %s case %s: choose one thing it does: go to a stage, finish the run or return to an earlier stage", id, value)
			}
			if c.ReturnTo == "" && (c.MaxReturns != 0 || c.OnLimit != "") {
				return fmt.Errorf("decision %s case %s: max_returns and on_limit belong to a return", id, value)
			}
			switch {
			case c.To != "":
				if c.To == w.EntryStage || anc[c.To] {
					return fmt.Errorf("decision %s case %s: %s runs before %s decides: go forward to a later stage, or return to it", id, value, c.To, d.From)
				}
			case c.Finish != "":
				if !workflowOutcome(c.Finish) {
					return fmt.Errorf("decision %s case %s: unknown outcome %q", id, value, c.Finish)
				}
			default:
				if _, ok := w.Stages[c.ReturnTo]; !ok || !anc[c.ReturnTo] {
					return fmt.Errorf("decision %s case %s: return to %q, which is not %s or a stage before it", id, value, c.ReturnTo, d.From)
				}
				if c.MaxReturns <= 0 || !workflowOutcome(c.OnLimit) {
					return fmt.Errorf("decision %s case %s: a return needs a positive max_returns and an on_limit outcome", id, value)
				}
				feeds.add(c.ReturnTo, anc)
			}
		}
	}
	return nil
}

func caseValueError(v string) string {
	switch {
	case v == "" || v != strings.TrimSpace(v):
		return "must be nonblank and trimmed"
	case len(v) > MaxCaseValueLen:
		return fmt.Sprintf("is longer than %d bytes", MaxCaseValueLen)
	case !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0:
		return "must be printable text"
	}
	return ""
}

func workflowOutcome(name string) bool {
	return name == "succeeded" || name == "needs_attention" || name == "failed"
}

func FindWorkflow(ws []Workflow, name string) (Workflow, bool) {
	for _, w := range ws {
		if w.Name == name {
			return w, true
		}
	}
	return Workflow{}, false
}

func UpsertWorkflow(s FleetSettings, w Workflow) (FleetSettings, error) {
	if err := w.Validate(s.Agents); err != nil {
		return s, err
	}
	if err := w.ValidateStarts(s.Workflows); err != nil {
		return s, err
	}
	s.Workflows = slices.Clone(s.Workflows)
	for i, old := range s.Workflows {
		if old.Name == w.Name {
			s.Workflows[i] = w
			return s, nil
		}
	}
	s.Workflows = append(s.Workflows, w)
	return s, nil
}

func DeleteWorkflow(s FleetSettings, name string) (FleetSettings, error) {
	for _, t := range s.Triggers {
		if t.Workflow == name {
			return s, fmt.Errorf("workflow %q is referenced by trigger %q", name, t.Name)
		}
	}
	for _, w := range s.Workflows {
		if w.Name == name {
			continue
		}
		for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
			if start := w.Stages[id].Start; start != nil && start.Workflow == name {
				return s, fmt.Errorf("workflow %q is started by workflow %q stage %s", name, w.Name, id)
			}
		}
	}
	for i, w := range s.Workflows {
		if w.Name == name {
			s.Workflows = slices.Delete(slices.Clone(s.Workflows), i, i+1)
			return s, nil
		}
	}
	return s, fmt.Errorf("workflow %q not found", name)
}

// Clone isolates an editable graph from the saved definition.
func (w Workflow) Clone() Workflow {
	w.Returns = maps.Clone(w.Returns)
	w.Stages = maps.Clone(w.Stages)
	for id, s := range w.Stages {
		s.Inputs = maps.Clone(s.Inputs)
		s.ReturnInputs = maps.Clone(s.ReturnInputs)
		s.Routes = maps.Clone(s.Routes)
		if s.Back != nil {
			b := *s.Back
			s.Back = &b
		}
		if s.Notify != nil {
			n := *s.Notify
			s.Notify = &n
		}
		if s.Start != nil {
			start := *s.Start
			s.Start = &start
		}
		w.Stages[id] = s
	}
	if w.Decisions != nil {
		w.Decisions = maps.Clone(w.Decisions)
		for id, d := range w.Decisions {
			d.Cases = maps.Clone(d.Cases)
			w.Decisions[id] = d
		}
	}
	return w
}

// ReturnsTo says whether a route, a decision's case or a stage's way back
// sends the run back to stage.
func (w Workflow) ReturnsTo(stage string) bool {
	for _, s := range w.Stages {
		if s.Back != nil && s.Back.To == stage {
			return true
		}
		for _, r := range s.Routes {
			if r.ReturnTo == stage {
				return true
			}
		}
	}
	for _, d := range w.Decisions {
		for _, c := range d.Cases {
			if c.ReturnTo == stage {
				return true
			}
		}
	}
	return false
}

// WithoutStage removes a stage and every reference to it: inputs, returns,
// ways back, the decision on it, the cases that lead to it and what the
// workflow returns of it.
func (w Workflow) WithoutStage(id string) Workflow {
	w = w.Clone()
	delete(w.Stages, id)
	maps.DeleteFunc(w.Returns, func(_, ref string) bool { return ref == "stages."+id+".output" })
	for other, t := range w.Stages {
		for k, ref := range t.Inputs {
			if ref == "stages."+id+".output" {
				delete(t.Inputs, k)
			}
		}
		for k, ref := range t.ReturnInputs {
			if ref == "previous."+id+".output" {
				delete(t.ReturnInputs, k)
			}
		}
		for k, r := range t.Routes {
			if r.ReturnTo == id {
				delete(t.Routes, k)
			}
		}
		if len(t.Routes) == 0 {
			t.SwitchOn = ""
		}
		if t.Back != nil && t.Back.To == id {
			t.Back = nil
		}
		w.Stages[other] = t
	}
	for did, d := range w.Decisions {
		if d.From == id {
			delete(w.Decisions, did)
			continue
		}
		for value, c := range d.Cases {
			if c.To == id || c.ReturnTo == id {
				delete(d.Cases, value)
			}
		}
		if len(d.Cases) == 0 {
			delete(w.Decisions, did)
		}
	}
	return w
}
