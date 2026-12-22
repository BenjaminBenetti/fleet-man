package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

// editAutomation runs one of the fleet package's automation edits on a fleet's
// settings: agents, triggers and workflows are written back, every other
// setting stays as it is.
func (b *Bridge) editAutomation(ctx context.Context, name string, edit func(fleet.FleetSettings) (fleet.FleetSettings, error)) (*fleetgrpc.MutationReply, error) {
	return b.svc.editSettings(ctx, name, func(p *fleetgrpc.FleetSettings) error {
		next, err := edit(protoconv.FleetSettingsFromProto(p))
		if err != nil {
			return err
		}
		p.Agents = protoconv.AgentsToProto(next.Agents)
		p.Triggers = protoconv.TriggersToProto(next.Triggers)
		p.Workflows = protoconv.WorkflowsToProto(next.Workflows)
		return nil
	})
}

// decodeProto reads a protojson parameter.
func decodeProto(raw json.RawMessage, into proto.Message) error {
	if len(raw) == 0 {
		return nil
	}
	if err := unmarshaler.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("bad parameters: %w", err)
	}
	return nil
}

// decodeItem reads a whole new item into msg, or patches the stored one in it:
// an edit leaves alone what another client changes meanwhile.
func decodeItem(item, patch json.RawMessage, msg proto.Message) error {
	if len(patch) > 0 {
		return mergePatch(msg.ProtoReflect(), patch)
	}
	proto.Reset(msg)
	return decodeProto(item, msg)
}

func decodeWorkflow(raw json.RawMessage) (fleet.Workflow, error) {
	p := &fleetgrpc.Workflow{}
	if err := decodeProto(raw, p); err != nil {
		return fleet.Workflow{}, err
	}
	return protoconv.WorkflowsFromProto([]*fleetgrpc.Workflow{p})[0], nil
}

func workflowsEqual(a, b fleet.Workflow) bool {
	return proto.Equal(
		protoconv.WorkflowsToProto([]fleet.Workflow{a})[0],
		protoconv.WorkflowsToProto([]fleet.Workflow{b})[0],
	)
}

// saveWorkflow stores draft. base is the definition it was edited from, empty
// for a new one. links are the editor's changes to which triggers start it:
// they are written with the definition, or nothing is.
func (b *Bridge) saveWorkflow(ctx context.Context, fleetName string, base *fleet.Workflow, draft fleet.Workflow, links []triggerLink) (*fleetgrpc.MutationReply, error) {
	return b.editAutomation(ctx, fleetName, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
		stored, exists := fleet.FindWorkflow(s.Workflows, draft.Name)
		switch {
		case base == nil && exists:
			return s, errors.New("A workflow already has that name") //nolint:staticcheck // shown as is
		case base != nil && (!exists || !workflowsEqual(stored, *base)):
			return s, errors.New("This workflow changed in another editor. Reopen it to load the saved version.") //nolint:staticcheck // shown as is
		}
		s, err := fleet.UpsertWorkflow(s, draft)
		if err != nil {
			return s, err
		}
		return linkTriggers(s, draft.Name, links)
	})
}

// triggerLink is one change the workflow editor makes to which triggers start
// its workflow: a stored trigger assigned to it, or a new trigger.
type triggerLink struct {
	// Attach names a stored trigger that is to start the workflow instead of
	// what it starts now. Was is that trigger as the user saw it when they
	// confirmed replacing its target.
	Attach string          `json:"attach,omitempty"`
	Was    json.RawMessage `json:"was,omitempty"`
	// Create is a new trigger that starts the workflow.
	Create json.RawMessage `json:"create,omitempty"`
}

// maxTriggerLinks bounds one save's trigger changes.
const maxTriggerLinks = 64

// linkTriggers points the linked triggers at workflow, in s where the
// workflow is stored already. Only an assigned trigger's target changes: its
// type, schedule, filter, script, prompt, enabled state and name stay as they
// are stored now, even when they changed since it was chosen. It refuses
// (and so the whole save) when a trigger was deleted, or now starts something
// else than what the user agreed to replace.
func linkTriggers(s fleet.FleetSettings, workflow string, links []triggerLink) (fleet.FleetSettings, error) {
	if len(links) > maxTriggerLinks {
		return s, fmt.Errorf("too many trigger changes in one save (%d, max %d)", len(links), maxTriggerLinks)
	}
	for _, l := range links {
		var err error
		switch {
		case l.Attach != "" && len(l.Create) == 0:
			s, err = attachTrigger(s, workflow, l)
		case l.Attach == "" && len(l.Create) > 0:
			msg := &fleetgrpc.Trigger{}
			if err := decodeProto(l.Create, msg); err != nil {
				return s, err
			}
			t := protoconv.TriggersFromProto([]*fleetgrpc.Trigger{msg})[0]
			t.Workflow, t.AgentNames = workflow, nil
			s, err = fleet.AddTrigger(s, t)
		default:
			err = errors.New("a trigger change either assigns a stored trigger or adds a new one")
		}
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

func attachTrigger(s fleet.FleetSettings, workflow string, l triggerLink) (fleet.FleetSettings, error) {
	have, ok := fleet.FindTrigger(s.Triggers, l.Attach)
	if !ok {
		return s, fmt.Errorf("Trigger %q was deleted in the meantime, so nothing was saved: remove it from this workflow's triggers and save again", l.Attach) //nolint:staticcheck // shown as is
	}
	if have.Workflow == workflow && len(have.AgentNames) == 0 {
		return s, nil
	}
	if len(l.Was) == 0 {
		return s, fmt.Errorf("assigning trigger %q needs the target it was confirmed with", l.Attach)
	}
	was := &fleetgrpc.Trigger{}
	if err := decodeProto(l.Was, was); err != nil {
		return s, err
	}
	if have.Workflow != was.GetWorkflow() || !slices.Equal(have.AgentNames, was.GetAgentNames()) {
		return s, fmt.Errorf("Trigger %q now starts %s, not what you agreed to replace, so nothing was saved: remove it from this workflow's triggers and assign it again", l.Attach, describeTarget(have)) //nolint:staticcheck // shown as is
	}
	have.Workflow, have.AgentNames = workflow, nil
	return fleet.UpdateTrigger(s, l.Attach, have)
}

// describeTarget says what a trigger starts.
func describeTarget(t fleet.Trigger) string {
	switch {
	case t.Workflow != "":
		return fmt.Sprintf("workflow %q", t.Workflow)
	case len(t.AgentNames) == 1:
		return fmt.Sprintf("agent %q", t.AgentNames[0])
	case len(t.AgentNames) > 1:
		return fmt.Sprintf("agents %q", strings.Join(t.AgentNames, ", "))
	}
	return "nothing"
}

// orderBy returns in, reordered as names lists it; what names leaves out keeps
// its relative order at the end.
func orderBy[T any](in []T, names []string, name func(T) string) []T {
	rank := map[string]int{}
	for i, n := range names {
		rank[n] = i
	}
	out := slices.Clone(in)
	at := func(v T) int {
		if i, ok := rank[name(v)]; ok {
			return i
		}
		return len(names)
	}
	slices.SortStableFunc(out, func(a, b T) int { return at(a) - at(b) })
	return out
}

func (b *Bridge) registerAutomation() {
	type itemParams struct {
		Fleet    string          `json:"fleet"`
		Name     string          `json:"name"` // the item edited; empty adds one
		Item     json.RawMessage `json:"item"`
		Patch    json.RawMessage `json:"patch"` // of the item edited
		Base     json.RawMessage `json:"base"`
		Disabled bool            `json:"disabled"`
		// Triggers are the workflow editor's trigger changes, saved with
		// the workflow.
		Triggers []triggerLink `json:"triggers"`
		// Gen is the connection the item was edited on: a form that outlives
		// a switch must not save to the daemon the GUI is on by then.
		Gen int `json:"gen"`
	}
	edit := func(c *Call, p itemParams, fn func(fleet.FleetSettings) (fleet.FleetSettings, error)) (any, error) {
		return b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			if p.Gen != 0 && p.Gen != b.link.generation() {
				return s, errors.New("the GUI is on another fleet now")
			}
			return fn(s)
		})
	}
	on := func(method string, fn func(c *Call, p itemParams) (any, error)) {
		b.on(method, func(c *Call, raw json.RawMessage) (any, error) {
			var p itemParams
			if err := bind(raw, &p); err != nil {
				return nil, err
			}
			return fn(c, p)
		})
	}

	on("agent.save", func(c *Call, p itemParams) (any, error) {
		return edit(c, p, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			msg := &fleetgrpc.Agent{}
			if p.Name != "" {
				have, ok := fleet.FindAgent(s.Agents, p.Name)
				if !ok {
					return s, fmt.Errorf("agent %q not found", p.Name)
				}
				msg = protoconv.AgentsToProto([]fleet.Agent{have})[0]
			}
			if err := decodeItem(p.Item, p.Patch, msg); err != nil {
				return s, err
			}
			a := protoconv.AgentsFromProto([]*fleetgrpc.Agent{msg})[0]
			if p.Name == "" {
				return fleet.AddAgent(s, a)
			}
			return fleet.UpdateAgent(s, p.Name, a)
		})
	})
	on("agent.delete", func(c *Call, p itemParams) (any, error) {
		return b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			return fleet.DeleteAgent(s, p.Name)
		})
	})
	on("agent.defaultCommand", func(_ *Call, p itemParams) (any, error) {
		f := fleetNamed(b.link.lastState(), p.Fleet)
		return map[string]string{"command": protoconv.FleetSettingsFromProto(f.GetSettings()).DefaultAutomationCommand()}, nil
	})
	on("trigger.save", func(c *Call, p itemParams) (any, error) {
		return edit(c, p, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			msg := &fleetgrpc.Trigger{}
			if p.Name != "" {
				have, ok := fleet.FindTrigger(s.Triggers, p.Name)
				if !ok {
					return s, fmt.Errorf("trigger %q not found", p.Name)
				}
				msg = protoconv.TriggersToProto([]fleet.Trigger{have})[0]
			}
			if err := decodeItem(p.Item, p.Patch, msg); err != nil {
				return s, err
			}
			t := protoconv.TriggersFromProto([]*fleetgrpc.Trigger{msg})[0]
			if p.Name == "" {
				return fleet.AddTrigger(s, t)
			}
			return fleet.UpdateTrigger(s, p.Name, t)
		})
	})
	on("trigger.delete", func(c *Call, p itemParams) (any, error) {
		return b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			return fleet.DeleteTrigger(s, p.Name)
		})
	})
	on("trigger.setDisabled", func(c *Call, p itemParams) (any, error) {
		return b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			t, ok := fleet.FindTrigger(s.Triggers, p.Name)
			if !ok {
				return s, fmt.Errorf("trigger %q not found", p.Name)
			}
			t.Disabled = p.Disabled
			return fleet.UpdateTrigger(s, p.Name, t)
		})
	})
	// trigger.validate reports what is wrong with a draft, field by field.
	on("trigger.validate", func(_ *Call, p itemParams) (any, error) {
		msg := &fleetgrpc.Trigger{}
		if err := decodeProto(p.Item, msg); err != nil {
			return nil, err
		}
		problems := map[string]string{}
		if msg.GetCron() != "" {
			if err := fleet.ValidateCron(msg.GetCron()); err != nil {
				problems["cron"] = err.Error()
			}
		}
		if msg.GetJsonPath() != "" {
			if err := fleet.ValidateJSONPath(msg.GetJsonPath()); err != nil {
				problems["jsonPath"] = err.Error()
			}
		}
		if msg.GetRegex() != "" {
			if _, err := regexp.Compile(msg.GetRegex()); err != nil {
				problems["regex"] = err.Error()
			}
		}
		return problems, nil
	})
	// trigger.check is what adding a new trigger would refuse, without adding
	// it: the workflow editor keeps a trigger for a workflow it has not saved
	// until it saves both. It answers the trigger as it would be stored.
	on("trigger.check", func(_ *Call, p itemParams) (any, error) {
		msg := &fleetgrpc.Trigger{}
		if err := decodeProto(p.Item, msg); err != nil {
			return nil, err
		}
		t := protoconv.TriggersFromProto([]*fleetgrpc.Trigger{msg})[0]
		f := fleetNamed(b.link.lastState(), p.Fleet)
		if f == nil {
			return nil, fmt.Errorf("fleet %s not found", p.Fleet)
		}
		s := protoconv.FleetSettingsFromProto(f.GetSettings())
		target := t.Workflow
		t.AgentNames = nil
		if target == "" {
			t.Workflow = "\x00the workflow being edited"
		}
		norm, err := fleet.NormalizeTrigger(t, nil, append(slices.Clone(s.Workflows), fleet.Workflow{Name: t.Workflow})...)
		if err != nil {
			return nil, err
		}
		if _, taken := fleet.FindTrigger(s.Triggers, norm.Name); taken {
			return nil, fmt.Errorf("trigger %q already exists", norm.Name)
		}
		norm.Workflow = target
		return protoconv.TriggersToProto([]fleet.Trigger{norm})[0], nil
	})
	// trigger.test runs a webhook trigger's filter over a sample body.
	b.on("trigger.test", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Item json.RawMessage `json:"item"`
			Body string          `json:"body"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		msg := &fleetgrpc.Trigger{}
		if err := decodeProto(p.Item, msg); err != nil {
			return nil, err
		}
		t := protoconv.TriggersFromProto([]*fleetgrpc.Trigger{msg})[0]
		t.Disabled = false
		return map[string]bool{"matches": t.MatchesWebhook([]byte(p.Body))}, nil
	})

	on("workflow.save", func(c *Call, p itemParams) (any, error) {
		draft, err := decodeWorkflow(p.Item)
		if err != nil {
			return nil, err
		}
		var base *fleet.Workflow
		if len(p.Base) > 0 && string(p.Base) != "null" {
			w, err := decodeWorkflow(p.Base)
			if err != nil {
				return nil, err
			}
			base = &w
		}
		return b.saveWorkflow(c.ctx, p.Fleet, base, draft, p.Triggers)
	})
	on("workflow.delete", func(c *Call, p itemParams) (any, error) {
		return b.editAutomation(c.ctx, p.Fleet, func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
			return fleet.DeleteWorkflow(s, p.Name)
		})
	})
	on("workflow.validate", func(_ *Call, p itemParams) (any, error) {
		draft, err := decodeWorkflow(p.Item)
		if err != nil {
			return nil, err
		}
		s := fleetNamed(b.link.lastState(), p.Fleet).GetSettings()
		if err := draft.Validate(protoconv.AgentsFromProto(s.GetAgents())); err != nil {
			return map[string]string{"error": err.Error()}, nil
		}
		if err := draft.ValidateStarts(protoconv.WorkflowsFromProto(s.GetWorkflows())); err != nil {
			return map[string]string{"error": err.Error()}, nil
		}
		return map[string]string{"error": ""}, nil
	})
	// workflow.brief is what each visit of a stage of a draft is told besides
	// where its inputs are: the stage's instructions and its decision's cases.
	b.on("workflow.brief", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Item  json.RawMessage `json:"item"`
			Stage string          `json:"stage"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		draft, err := decodeWorkflow(p.Item)
		if err != nil {
			return nil, err
		}
		brief := draft.Brief(p.Stage)
		return map[string]any{"text": brief.Text(), "brief": brief}, nil
	})
	b.on("workflow.parse", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			YAML string `json:"yaml"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		w, err := fleet.ParseWorkflow([]byte(p.YAML))
		if err != nil {
			return nil, err
		}
		return protoconv.WorkflowsToProto([]fleet.Workflow{w})[0], nil
	})
	on("workflow.yaml", func(_ *Call, p itemParams) (any, error) {
		w, err := decodeWorkflow(p.Item)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(w); err != nil {
			return nil, err
		}
		return map[string]string{"yaml": buf.String()}, nil
	})
	b.on("workflow.run", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet string `json:"fleet"`
			RunID string `json:"runId"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(c.ctx, 6*mutationTimeout)
		defer cancel()
		svc, err := b.link.service(ctx)
		if err != nil {
			return nil, err
		}
		body, err := fleetclient.ReadWorkflowRun(ctx, svc, &fleetgrpc.GetWorkflowRunRequest{Fleet: p.Fleet, RunId: p.RunID})
		if err != nil {
			return nil, err
		}
		// As text: its payloads hold numbers JavaScript would round.
		return map[string]string{"run": string(body)}, nil
	})
	b.on("workflow.start", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet    string `json:"fleet"`
			Workflow string `json:"workflow"`
			Input    string `json:"input"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Input) == "" {
			p.Input = "{}"
		}
		id := ""
		err := b.link.call(c.ctx, 6*mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			reply, err := svc.StartWorkflow(ctx, &fleetgrpc.StartWorkflowRequest{Fleet: p.Fleet, Workflow: p.Workflow, InputJson: []byte(p.Input)})
			id = reply.GetRunId()
			return err
		})
		return map[string]string{"runId": id}, err
	})
	// automation.order rearranges a fleet's agents, triggers, workflows or
	// layout presets (drag and drop).
	b.on("automation.order", func(c *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Fleet string   `json:"fleet"`
			Kind  string   `json:"kind"`
			Names []string `json:"names"`
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return b.svc.editSettings(c.ctx, p.Fleet, func(s *fleetgrpc.FleetSettings) error {
			switch p.Kind {
			case "agents":
				s.Agents = orderBy(s.Agents, p.Names, (*fleetgrpc.Agent).GetName)
			case "triggers":
				s.Triggers = orderBy(s.Triggers, p.Names, (*fleetgrpc.Trigger).GetName)
			case "workflows":
				s.Workflows = orderBy(s.Workflows, p.Names, (*fleetgrpc.Workflow).GetName)
			case "layouts":
				s.LayoutPresets = orderBy(s.LayoutPresets, p.Names, (*fleetgrpc.LayoutPreset).GetName)
			default:
				return fmt.Errorf("unknown list %q", p.Kind)
			}
			return nil
		})
	})

	// layout.save adds or replaces a layout preset by name; previous is the
	// name of the one being edited.
	on("layout.save", func(c *Call, p itemParams) (any, error) {
		msg := &fleetgrpc.LayoutPreset{}
		if err := decodeProto(p.Item, msg); err != nil {
			return nil, err
		}
		preset, err := fleet.NormalizeLayoutPreset(protoconv.LayoutPresetsFromProto([]*fleetgrpc.LayoutPreset{msg})[0])
		if err != nil {
			return nil, err
		}
		norm := protoconv.LayoutPresetsToProto([]fleet.LayoutPreset{preset})[0]
		return b.svc.editSettings(c.ctx, p.Fleet, func(s *fleetgrpc.FleetSettings) error {
			at := -1
			for i, l := range s.LayoutPresets {
				switch l.GetName() {
				case p.Name:
					at = i
				case norm.GetName():
					return fmt.Errorf("a layout named %q already exists", norm.GetName())
				}
			}
			switch {
			case p.Name == "":
				s.LayoutPresets = append(slices.Clone(s.LayoutPresets), norm)
			case at < 0:
				return fmt.Errorf("layout %q not found", p.Name)
			default:
				s.LayoutPresets = slices.Clone(s.LayoutPresets)
				s.LayoutPresets[at] = norm
			}
			return nil
		})
	})
	on("layout.delete", func(c *Call, p itemParams) (any, error) {
		return b.svc.editSettings(c.ctx, p.Fleet, func(s *fleetgrpc.FleetSettings) error {
			s.LayoutPresets = slices.DeleteFunc(slices.Clone(s.LayoutPresets), func(l *fleetgrpc.LayoutPreset) bool { return l.GetName() == p.Name })
			return nil
		})
	})

	type mountParams struct {
		Fleet string `json:"fleet"`
		// Add refuses a path that is mounted already.
		Add        bool   `json:"add"`
		Path       string `json:"path"`
		HostFolder string `json:"hostFolder"`
	}
	mount := func(edit func(fleet.FleetSettings, mountParams) (fleet.FleetSettings, error)) func(*Call, json.RawMessage) (any, error) {
		return func(c *Call, raw json.RawMessage) (any, error) {
			var p mountParams
			if err := bind(raw, &p); err != nil {
				return nil, err
			}
			return b.svc.editSettings(c.ctx, p.Fleet, func(s *fleetgrpc.FleetSettings) error {
				next, err := edit(protoconv.FleetSettingsFromProto(s), p)
				if err != nil {
					return err
				}
				s.CustomMounts, s.CustomMountHostFolders = next.CustomMounts, next.CustomMountHostFolders
				return nil
			})
		}
	}
	b.on("mount.set", mount(func(s fleet.FleetSettings, p mountParams) (fleet.FleetSettings, error) {
		if path, err := fleet.NormalizeCustomMount(p.Path); p.Add && err == nil && slices.Contains(s.CustomMounts, path) {
			return s, fmt.Errorf("%s is already mounted", path)
		}
		return fleet.SetCustomMount(s, p.Path, p.HostFolder)
	}))
	b.on("mount.remove", mount(func(s fleet.FleetSettings, p mountParams) (fleet.FleetSettings, error) {
		return fleet.RemoveCustomMount(s, p.Path)
	}))

	// validate checks what the user typed, with the daemon's own rules.
	b.on("validate", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ Kind, Value string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		check, ok := validators[p.Kind]
		if !ok {
			return nil, fmt.Errorf("unknown validator %q", p.Kind)
		}
		if err := check(p.Value); err != nil {
			return map[string]string{"error": err.Error()}, nil
		}
		return map[string]string{"error": ""}, nil
	})
}

var validators = map[string]func(string) error{
	"fleetName":    fleet.ValidateFleetName,
	"instanceName": fleet.ValidateInstanceName,
	"displayName":  fleet.ValidateDisplayName,
	"cron":         fleet.ValidateCron,
	"jsonPath":     fleet.ValidateJSONPath,
	"regex":        func(v string) error { _, err := regexp.Compile(v); return err },
	"coderWorkspace": func(v string) error {
		return fleet.NormalizeCoderSettings(&fleet.FleetSettings{CoderWorkspaceName: v})
	},
	"mountPath":  func(v string) error { _, err := fleet.NormalizeCustomMount(v); return err },
	"hostFolder": func(v string) error { _, err := fleet.NormalizeCustomMountHostFolder(v); return err },
	"pluginEnv":  func(v string) error { return fleet.ValidatePluginEnv(splitLines(v)) },
	"extraPath":  func(v string) error { return fleet.ValidateExtraPath(splitLines(v)) },
}

func splitLines(v string) []string {
	var out []string
	for _, line := range strings.Split(v, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}
