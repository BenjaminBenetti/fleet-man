package fleet

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// A stage's named inputs are its forward edges. Returns are the only cycles.
// Stages start when their inputs are there: the entry stage, and those that only
// read the trigger payload, start with the run.
type Workflow struct {
	Name       string                   `json:"name" yaml:"name"`
	EntryStage string                   `json:"entry_stage" yaml:"entry_stage"`
	Stages     map[string]WorkflowStage `json:"stages" yaml:"stages"`
}

type WorkflowStage struct {
	Agent        string                   `json:"agent" yaml:"agent"`
	Inputs       map[string]string        `json:"inputs" yaml:"inputs"`
	ReturnInputs map[string]string        `json:"return_inputs,omitempty" yaml:"return_inputs,omitempty"`
	SwitchOn     string                   `json:"switch_on,omitempty" yaml:"switch_on,omitempty"`
	Routes       map[string]WorkflowRoute `json:"routes,omitempty" yaml:"routes,omitempty"`
}

type WorkflowRoute struct {
	Finish     string      `json:"finish,omitempty" yaml:"finish,omitempty"`
	ReturnTo   string      `json:"return_to,omitempty" yaml:"return_to,omitempty"`
	MaxReturns ReturnLimit `json:"max_returns,omitempty" yaml:"max_returns,omitempty"`
	OnLimit    string      `json:"on_limit,omitempty" yaml:"on_limit,omitempty"`
}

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

// Ancestors follows the current-submission edges, including the stage itself.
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
	}
	visit(id)
	return seen
}

func (w Workflow) Validate(agents []Agent) error {
	if strings.TrimSpace(w.Name) == "" || w.Name != strings.TrimSpace(w.Name) {
		return fmt.Errorf("workflow needs a nonblank, trimmed name")
	}
	if len(w.Stages) > maxAutomationListLen {
		return fmt.Errorf("too many stages")
	}
	if _, ok := w.Stages[w.EntryStage]; !ok {
		return fmt.Errorf("unknown entry_stage %q", w.EntryStage)
	}
	targets := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
		st := w.Stages[id]
		if !workflowID.MatchString(id) {
			return fmt.Errorf("invalid stage id %q", id)
		}
		if _, ok := FindAgent(agents, st.Agent); !ok {
			return fmt.Errorf("stage %s: unknown agent %q", id, st.Agent)
		}
		connected := id == w.EntryStage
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
			targets[r.ReturnTo] = true
			for k, ref := range w.Stages[r.ReturnTo].ReturnInputs {
				src, _ := WorkflowSource(ref, "previous")
				if !anc[src] {
					return fmt.Errorf("stage %s route %s: previous output for %s is unavailable", id, key, k)
				}
			}
		}
	}
	for id, st := range w.Stages {
		if len(st.ReturnInputs) > 0 && !targets[id] {
			return fmt.Errorf("stage %s declares return_inputs without a return route", id)
		}
	}
	return nil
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
	w.Stages = maps.Clone(w.Stages)
	for id, s := range w.Stages {
		s.Inputs = maps.Clone(s.Inputs)
		s.ReturnInputs = maps.Clone(s.ReturnInputs)
		s.Routes = maps.Clone(s.Routes)
		w.Stages[id] = s
	}
	return w
}
