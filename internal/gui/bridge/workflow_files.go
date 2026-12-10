package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"google.golang.org/protobuf/proto"
)

// Workflow export files, on the machine the GUI runs on: a stored workflow
// with the agents it runs and the triggers that start it, written to a file
// the user chose, and read back into a fleet, on this daemon or another.

// agentPlan is one agent of an import's plan as the renderer has it.
type agentPlan struct {
	Name string `json:"name"`
	// Agent is the file's definition (protojson), null when it has none.
	Agent   json.RawMessage   `json:"agent"`
	Stages  []string          `json:"stages"`
	Same    string            `json:"same"`
	Named   bool              `json:"named"`
	Differs []string          `json:"differs"`
	Choice  fleet.AgentChoice `json:"choice"`
}

// triggerPlan is one trigger of an import's plan as the renderer has it.
type triggerPlan struct {
	Trigger json.RawMessage     `json:"trigger"`
	Same    string              `json:"same"`
	Taken   bool                `json:"taken"`
	Choice  fleet.TriggerChoice `json:"choice"`
}

// importPlan is what workflow.inspect answers: the file as it was read, to
// send back to workflow.import, and what importing it would do.
type importPlan struct {
	Text     string          `json:"text"`
	Workflow json.RawMessage `json:"workflow"`
	Taken    bool            `json:"taken"`
	Agents   []agentPlan     `json:"agents"`
	Triggers []triggerPlan   `json:"triggers"`
}

func protoRaw(m proto.Message) (json.RawMessage, error) {
	return marshaler.Marshal(m)
}

// readExport reads a workflow export file of this machine, no larger than one
// may be.
func readExport(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%q is not an absolute path", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fleet.MaxWorkflowExportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > fleet.MaxWorkflowExportBytes {
		return nil, fmt.Errorf("%s is larger than a workflow export may be (%d MiB)", filepath.Base(path), fleet.MaxWorkflowExportBytes>>20)
	}
	return data, nil
}

// planImport is what importing the export text into a fleet of settings s
// would do.
func planImport(s fleet.FleetSettings, text string) (*importPlan, error) {
	x, err := fleet.ParseWorkflowExport([]byte(text))
	if err != nil {
		return nil, err
	}
	plan, err := fleet.PlanWorkflowImport(s, x)
	if err != nil {
		return nil, err
	}
	out := &importPlan{Text: text, Taken: plan.Taken, Agents: []agentPlan{}, Triggers: []triggerPlan{}}
	if out.Workflow, err = protoRaw(protoconv.WorkflowsToProto([]fleet.Workflow{x.Workflow})[0]); err != nil {
		return nil, err
	}
	for _, a := range plan.Agents {
		ap := agentPlan{Name: a.Name, Agent: json.RawMessage("null"), Stages: a.Stages, Same: a.Same, Named: a.Named, Differs: append([]string{}, a.Differs...), Choice: a.Choice}
		if a.Agent != nil {
			if ap.Agent, err = protoRaw(protoconv.AgentsToProto([]fleet.Agent{*a.Agent})[0]); err != nil {
				return nil, err
			}
		}
		out.Agents = append(out.Agents, ap)
	}
	for _, t := range plan.Triggers {
		raw, err := protoRaw(protoconv.TriggersToProto([]fleet.Trigger{t.Trigger})[0])
		if err != nil {
			return nil, err
		}
		out.Triggers = append(out.Triggers, triggerPlan{Trigger: raw, Same: t.Same, Taken: t.Taken, Choice: t.Choice})
	}
	return out, nil
}

func (b *Bridge) registerWorkflowFiles() {
	// workflow.export writes a stored workflow, the agents it runs and the
	// triggers that start it to path.
	b.on("workflow.export", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet string `json:"fleet"`
			Name  string `json:"name"`
			Path  string `json:"path"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(p.Path) {
			return nil, fmt.Errorf("%q is not an absolute path", p.Path)
		}
		f := fleetNamed(b.link.lastState(), p.Fleet)
		if f == nil {
			return nil, fmt.Errorf("fleet %s not found", p.Fleet)
		}
		x, err := fleet.ExportWorkflow(protoconv.FleetSettingsFromProto(f.GetSettings()), p.Name)
		if err != nil {
			return nil, err
		}
		data, err := x.YAML()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(p.Path, data, 0o644); err != nil {
			return nil, err
		}
		return map[string]any{"path": p.Path, "agents": len(x.Agents), "triggers": len(x.Triggers)}, nil
	})
	// workflow.inspect reads an export, from a file of this machine or as
	// text, and says what importing it into the fleet would do.
	b.on("workflow.inspect", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet string `json:"fleet"`
			Path  string `json:"path"`
			Text  string `json:"text"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if p.Path != "" {
			data, err := readExport(p.Path)
			if err != nil {
				return nil, err
			}
			p.Text = string(data)
		}
		f := fleetNamed(b.link.lastState(), p.Fleet)
		if f == nil {
			return nil, fmt.Errorf("fleet %s not found", p.Fleet)
		}
		return planImport(protoconv.FleetSettingsFromProto(f.GetSettings()), p.Text)
	})
	// workflow.import imports an export as the user chose, with the trigger
	// changes of their own they made in the same dialog, in one change of
	// the fleet's settings, or not at all.
	b.on("workflow.import", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet   string               `json:"fleet"`
			Text    string               `json:"text"`
			Choices fleet.WorkflowImport `json:"choices"`
			// Triggers are the user's own triggers assigned to it, or new
			// ones, as the workflow editor saves them.
			Triggers []triggerLink `json:"triggers"`
			Gen      int           `json:"gen"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		x, err := fleet.ParseWorkflowExport([]byte(p.Text))
		if err != nil {
			return nil, err
		}
		var done fleet.WorkflowImportResult
		reply, err := b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			if p.Gen != 0 && p.Gen != b.link.generation() {
				return s, errors.New("the GUI is on another fleet now")
			}
			next, res, err := fleet.ImportWorkflow(s, x, p.Choices)
			if err != nil {
				return s, err
			}
			done = res
			return linkTriggers(next, res.Workflow, p.Triggers)
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"warnings": append([]string{}, reply.GetWarnings()...), "result": done}, nil
	})
}
