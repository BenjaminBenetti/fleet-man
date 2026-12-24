package fleet

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// A start stage starts another workflow of the fleet instead of running an
// agent. The new run's trigger payload is the stage's inputs as one JSON
// object. It needs no instance.
//
// It is done as soon as that run has started, and its result is only which run
// that is, so nothing decides on it. One that waits is done when that run has
// ended, however it ended, and its result says how and with what result: a
// decision may read it.
type WorkflowStart struct {
	// Workflow is the name of the workflow it starts, which may be its own.
	Workflow string `json:"workflow" yaml:"workflow"`
	// Wait makes the stage wait for the run it starts.
	Wait bool `json:"wait,omitempty" yaml:"wait,omitempty"`
}

// MaxWorkflowChain bounds the runs that start each other in a row, the first
// one included: workflows may start each other in a cycle.
const MaxWorkflowChain = 10

// Agentless says whether the daemon does the stage itself, a notify or start
// stage: it has no agent and needs no instance.
func (st WorkflowStage) Agentless() bool {
	return st.Notify != nil || st.Start != nil
}

func validateStart(id string, st WorkflowStage) error {
	switch {
	case strings.TrimSpace(st.Start.Workflow) == "":
		return fmt.Errorf("stage %s starts a workflow, but names no workflow", id)
	case st.Notify != nil:
		return fmt.Errorf("stage %s starts a workflow, so it cannot notify: let another stage notify", id)
	case st.Agent != "":
		return fmt.Errorf("stage %s starts a workflow, so it has no agent: remove agent %q, or start", id, st.Agent)
	case strings.TrimSpace(st.Prompt) != "":
		return fmt.Errorf("stage %s starts a workflow, so it has no instructions: that workflow gets its inputs", id)
	case len(st.ReturnInputs) > 0:
		return fmt.Errorf("stage %s starts a workflow, so it takes no return_inputs", id)
	case st.SwitchOn != "" || len(st.Routes) > 0:
		return fmt.Errorf("stage %s starts a workflow, so its result routes nothing", id)
	case st.Back != nil:
		return fmt.Errorf("stage %s starts a workflow, so it has no way back", id)
	}
	return nil
}

// ValidateStarts checks that each workflow w's stages start is one of
// workflows, the fleet's, or w itself, and that w does not wait for itself,
// directly or through others: with a memory limit, a run that waits could hold
// the memory that the run it waits for needs. Validate knows only the agents.
func (w Workflow) ValidateStarts(workflows []Workflow) error {
	for _, id := range slices.Sorted(maps.Keys(w.Stages)) {
		start := w.Stages[id].Start
		if start == nil || start.Workflow == w.Name {
			continue
		}
		if _, ok := FindWorkflow(workflows, start.Workflow); !ok {
			return fmt.Errorf("stage %s starts workflow %q, which the fleet does not have", id, start.Workflow)
		}
	}
	if loop := w.waitLoop(workflows); loop != nil {
		return fmt.Errorf("workflow %s would wait for itself (%s): let one of these stages start its workflow without waiting", w.Name, strings.Join(loop, " → "))
	}
	return nil
}

// waitLoop is a chain of workflows that wait for each other from w back to w,
// or nil. w stands for the saved workflow of its name.
func (w Workflow) waitLoop(workflows []Workflow) []string {
	seen := map[string]bool{}
	var walk func(Workflow) []string
	walk = func(at Workflow) []string {
		for _, id := range slices.Sorted(maps.Keys(at.Stages)) {
			start := at.Stages[id].Start
			if start == nil || !start.Wait {
				continue
			}
			if start.Workflow == w.Name {
				return []string{at.Name, w.Name}
			}
			if seen[start.Workflow] {
				continue
			}
			seen[start.Workflow] = true
			if next, ok := FindWorkflow(workflows, start.Workflow); ok {
				if loop := walk(next); loop != nil {
					return append([]string{at.Name}, loop...)
				}
			}
		}
		return nil
	}
	return walk(w)
}
