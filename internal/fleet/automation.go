package fleet

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// Automation (issue #188) lets a fleet define Triggers that spin up Agents.
// Both lists are per-fleet config persisted inline on FleetSettings, validated
// here (TUI validates for immediate UX feedback; the server validates
// authoritatively in SetFleetSettings) and surfaced in the TUI's automation
// view. An Agent describes HOW a worker is launched (command + env); a Trigger
// describes WHEN, and names the Agent(s) it activates with the prompt to feed
// them.

// DefaultAgentCommand is the initial command offered for a new automation
// agent. Passing the prompt as Claude's positional argument starts a live,
// watchable Claude session that immediately works on the prompt — no separate
// keystroke injection needed. ${SYS_PROMPT}/${PROMPT} are substituted at trigger
// time (single-quote-escaped, see SubstituteAgentCommand), so the placeholders
// are wrapped in single quotes here.
const DefaultAgentCommand = "claude --system-prompt '${SYS_PROMPT}' '${PROMPT}'"

// DefaultAutomationCommand chooses an installed CLI for a new agent.
// Keep the established Claude default for mixed and unconfigured fleets.
func (s FleetSettings) DefaultAutomationCommand() string {
	if s.CodexMount && !s.ClaudeCodeMount {
		return codexAgentCommand
	}
	return DefaultAgentCommand
}

const codexAgentCommand = "codex -c 'developer_instructions=${SYS_PROMPT_TOML}' -- '${PROMPT}'"

// maxAutomationListLen bounds a fleet's trigger / agent lists so a corrupt or
// hostile settings write cannot mint an absurd number of entries (mirrors the
// bound on layout presets).
const maxAutomationListLen = 128

// TriggerType is the broad category of an automation trigger.
type TriggerType string

const (
	// TriggerSchedule fires its agents on a cron schedule.
	TriggerSchedule TriggerType = "schedule"
	// TriggerWebhook fires its agents when a matching event arrives on the
	// fleet gateway's webhook endpoint. (Delivering those events is out of
	// scope for issue #188 — only the definition is modeled here.)
	TriggerWebhook TriggerType = "webhook"
	// TriggerBash polls a user-supplied bash command on the same cron schedule
	// as TriggerSchedule, but only fires its agents when the command exits 0 —
	// the command's stdout becomes the event payload. It lets users build
	// arbitrary polling triggers where no webhook is available (e.g. checking an
	// API, a queue, or a file). The command runs on the fleet host with the
	// daemon's privileges, so it is author-supplied trusted config (like an
	// Agent's command), not attacker-supplied input. On timeout only the command
	// itself is killed, so the command should not leave background processes
	// running — an orphaned one keeps running on the host until it exits.
	TriggerBash TriggerType = "bash"
)

// IsCron reports whether triggers of this type fire on a cron schedule (and so
// carry a Cron expression): schedule triggers and bash triggers. Webhook
// triggers are event-driven and return false. The scheduler uses this to decide
// which triggers its cron loop must sample (see dueCronTriggers).
func (t TriggerType) IsCron() bool {
	return t == TriggerSchedule || t == TriggerBash
}

// WebhookFilterType selects how a webhook trigger decides whether an incoming
// event should fire its agents.
type WebhookFilterType string

const (
	// WebhookFilterRegex matches the raw event body against a regular
	// expression.
	WebhookFilterRegex WebhookFilterType = "regex"
	// WebhookFilterJSONPath compares the value at a JSON path against an
	// expected value.
	WebhookFilterJSONPath WebhookFilterType = "jsonpath"
)

// Agent is an automation worker definition: the command to launch and the
// environment to launch it in. Agents are spun up as ordinary fleet instances
// (they appear in the fleet view like any other instance) — they are just
// instances that a trigger created.
type Agent struct {
	// Name is the user-chosen label, unique within a fleet's agent list and
	// referenced by triggers.
	Name string `json:"name" yaml:"name"`

	// Command is the shell command that starts the agent, run in a fresh tmux
	// session (so the user can open it in the TUI and watch the agent work). It
	// may contain the ${PROMPT} and ${SYS_PROMPT} placeholders, substituted at
	// trigger time with the trigger's prompt and this agent's SystemPrompt
	// respectively — wrap them in single quotes (the default does). Empty falls
	// back to DefaultAgentCommand at normalization time. The agent's instance is
	// torn down after the agent goes inactive for longer than the automation idle
	// timeout.
	Command string `json:"command,omitempty" yaml:"command,omitempty"`

	// SystemPrompt steers the agent; it is injected into the ${SYS_PROMPT}
	// placeholder of Command.
	SystemPrompt string `json:"systemPrompt,omitempty" yaml:"system_prompt,omitempty"`

	// Backend is the env backend the agent's instance is provisioned on, the
	// same set offered when creating an instance. Empty falls back to
	// BackendDevcontainer.
	Backend BackendType `json:"backend,omitempty" yaml:"backend,omitempty"`

	// KubeCluster is the cluster connection (KubeCluster.ID) a Kubernetes
	// agent's instances are created on; empty for every other backend.
	KubeCluster string `json:"kube_cluster,omitempty" yaml:"kube_cluster,omitempty"`
}

// Trigger is an automation trigger: it activates one or more Agents with a
// prompt when its condition (a schedule, a webhook event, or a passing bash
// probe) is met.
type Trigger struct {
	// Name is the user-chosen label, unique within a fleet's trigger list.
	Name string `json:"name" yaml:"name"`

	// Type is the trigger category (schedule, webhook, or bash). Fields below are
	// interpreted per type (struct composition via a flat record).
	Type TriggerType `json:"type" yaml:"type"`

	// Workflow is the named workflow this trigger starts. A workflow export
	// (WorkflowExport) leaves it and AgentNames out of its YAML: the triggers
	// in it start the workflow in it.
	Workflow string `json:"workflow,omitempty" yaml:"-"`
	// AgentNames are the direct targets when Workflow is empty.
	AgentNames []string `json:"agentNames,omitempty" yaml:"-"`

	// Prompt is fed to the activated agents (into ${PROMPT}).
	Prompt string `json:"prompt,omitempty" yaml:"prompt,omitempty"`

	// Cron is the schedule expression (TriggerSchedule and TriggerBash): a
	// standard 5-field cron pattern. For a bash trigger it is when the Script is
	// polled, not when the agents fire — they fire only if the Script exits 0.
	Cron string `json:"cron,omitempty" yaml:"cron,omitempty"`

	// Script is the bash command a TriggerBash trigger runs each time its Cron is
	// due (TriggerBash only). A zero exit fires the agents and the command's
	// stdout becomes the event payload; a non-zero exit fires nothing. Runs on
	// the fleet host (see TriggerBash).
	Script string `json:"script,omitempty" yaml:"script,omitempty"`

	// WebhookName is appended to the fleet gateway's webhook URL for this
	// trigger (TriggerWebhook only).
	WebhookName string `json:"webhookName,omitempty" yaml:"webhook_name,omitempty"`

	// FilterType selects regex vs json-path filtering (TriggerWebhook only).
	FilterType WebhookFilterType `json:"filterType,omitempty" yaml:"filter_type,omitempty"`

	// Regex filters incoming events when FilterType is regex: the event fires
	// the agents when the expression matches.
	Regex string `json:"regex,omitempty" yaml:"regex,omitempty"`

	// JSONPath selects the value compared against JSONValue when FilterType is
	// json-path.
	JSONPath string `json:"jsonPath,omitempty" yaml:"json_path,omitempty"`

	// JSONValue is the value the JSONPath selection must equal to fire.
	JSONValue string `json:"jsonValue,omitempty" yaml:"json_value,omitempty"`

	// Disabled, when true, stops the trigger from firing: the scheduler skips it
	// (dueCronTriggers) and webhook delivery ignores it (collectWebhookFires), but
	// the definition is kept so it can be re-enabled. Defaults to false so a
	// freshly-created trigger — and every trigger persisted before this field
	// existed — fires as before.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`
}

// NormalizeAgent validates a single agent and returns its canonical form: the
// name is trimmed and must be non-empty, an empty command falls back to the
// default, and the backend defaults to devcontainer and must be valid.
func (s FleetSettings) NormalizeAgent(a Agent) (Agent, error) {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return Agent{}, fmt.Errorf("agent name is empty")
	}
	a.Command = strings.TrimSpace(a.Command)
	if a.Command == "" {
		a.Command = s.DefaultAutomationCommand()
	}
	if a.Backend == "" {
		a.Backend = BackendDevcontainer
	}
	if err := ValidateBackendType(a.Backend); err != nil {
		return Agent{}, fmt.Errorf("agent %q: %w", a.Name, err)
	}
	// The target is stored concretely: a Kubernetes agent names its
	// connection (a later change of the remembered default never moves an
	// agent), and no other agent carries one.
	a.KubeCluster = strings.TrimSpace(a.KubeCluster)
	switch {
	case a.Backend != BackendKubernetes:
		a.KubeCluster = ""
	case a.KubeCluster == "":
		return Agent{}, fmt.Errorf("agent %q: a kubernetes agent needs the cluster connection it runs on", a.Name)
	case strings.ContainsAny(a.KubeCluster, " \t\n/"):
		return Agent{}, fmt.Errorf("agent %q: %q is not a cluster connection id", a.Name, a.KubeCluster)
	}
	return a, nil
}

// DeployTarget is where the agent's instances are created. An agent from
// before the Backend field (Backend "") runs on devcontainer.
func (a Agent) DeployTarget() DeployTarget {
	if a.Backend == "" {
		return DeployTarget{Backend: BackendDevcontainer}
	}
	if a.Backend != BackendKubernetes {
		return DeployTarget{Backend: a.Backend}
	}
	return DeployTarget{Backend: a.Backend, KubeCluster: a.KubeCluster}
}

// NormalizeAgents validates every agent and returns the normalized list (input
// order preserved). A duplicate name (after trimming) is rejected — like layout
// presets, two agents sharing a name are ambiguous, not redundant no-ops.
func (s FleetSettings) NormalizeAgents(in []Agent) ([]Agent, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > maxAutomationListLen {
		return nil, fmt.Errorf("too many agents (%d, max %d)", len(in), maxAutomationListLen)
	}
	out := make([]Agent, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		norm, err := s.NormalizeAgent(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[norm.Name]; dup {
			return nil, fmt.Errorf("duplicate agent name %q", norm.Name)
		}
		seen[norm.Name] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

// NormalizeTrigger validates a single trigger against the set of known agent
// names and returns its canonical form. Fields not relevant to the trigger's
// type are cleared so the persisted record stays clean (e.g. a schedule trigger
// never carries stale webhook fields).
func NormalizeTrigger(t Trigger, agentNames map[string]struct{}, workflows ...Workflow) (Trigger, error) {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return Trigger{}, fmt.Errorf("trigger name is empty")
	}

	// Validate + dedup the agent references.
	if t.Workflow != "" {
		if len(t.AgentNames) > 0 {
			return Trigger{}, fmt.Errorf("trigger %q must select either a workflow or agents", t.Name)
		}
		if _, ok := FindWorkflow(workflows, t.Workflow); !ok {
			return Trigger{}, fmt.Errorf("trigger %q references unknown workflow %q", t.Name, t.Workflow)
		}
	} else if len(t.AgentNames) == 0 {
		return Trigger{}, fmt.Errorf("trigger %q activates no agents", t.Name)
	}
	seenAgent := make(map[string]struct{}, len(t.AgentNames))
	agents := make([]string, 0, len(t.AgentNames))
	for _, name := range t.AgentNames {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, dup := seenAgent[name]; dup {
			continue
		}
		if _, ok := agentNames[name]; !ok {
			return Trigger{}, fmt.Errorf("trigger %q references unknown agent %q", t.Name, name)
		}
		seenAgent[name] = struct{}{}
		agents = append(agents, name)
	}
	if len(agents) == 0 && t.Workflow == "" {
		return Trigger{}, fmt.Errorf("trigger %q activates no agents", t.Name)
	}
	t.AgentNames = agents

	switch t.Type {
	case TriggerSchedule:
		t.Cron = strings.TrimSpace(t.Cron)
		if err := ValidateCron(t.Cron); err != nil {
			return Trigger{}, fmt.Errorf("trigger %q: %w", t.Name, err)
		}
		// Clear the bash + webhook-only fields.
		t.Script = ""
		t.WebhookName, t.FilterType, t.Regex, t.JSONPath, t.JSONValue = "", "", "", "", ""
	case TriggerBash:
		t.Cron = strings.TrimSpace(t.Cron)
		if err := ValidateCron(t.Cron); err != nil {
			return Trigger{}, fmt.Errorf("trigger %q: %w", t.Name, err)
		}
		t.Script = strings.TrimSpace(t.Script)
		if t.Script == "" {
			return Trigger{}, fmt.Errorf("trigger %q: bash script is empty", t.Name)
		}
		// Clear webhook-only fields (Cron + Script are kept).
		t.WebhookName, t.FilterType, t.Regex, t.JSONPath, t.JSONValue = "", "", "", "", ""
	case TriggerWebhook:
		t.WebhookName = strings.TrimSpace(t.WebhookName)
		if t.WebhookName == "" {
			return Trigger{}, fmt.Errorf("trigger %q: webhook name is empty", t.Name)
		}
		switch t.FilterType {
		case WebhookFilterRegex:
			t.Regex = strings.TrimSpace(t.Regex)
			if t.Regex == "" {
				return Trigger{}, fmt.Errorf("trigger %q: webhook regex is empty", t.Name)
			}
			if _, err := regexp.Compile(t.Regex); err != nil {
				return Trigger{}, fmt.Errorf("trigger %q: invalid webhook regex: %w", t.Name, err)
			}
			t.JSONPath, t.JSONValue = "", ""
		case WebhookFilterJSONPath:
			t.JSONPath = strings.TrimSpace(t.JSONPath)
			if t.JSONPath == "" {
				return Trigger{}, fmt.Errorf("trigger %q: webhook json path is empty", t.Name)
			}
			if err := ValidateJSONPath(t.JSONPath); err != nil {
				return Trigger{}, fmt.Errorf("trigger %q: %w", t.Name, err)
			}
			t.JSONValue = strings.TrimSpace(t.JSONValue)
			t.Regex = ""
		default:
			return Trigger{}, fmt.Errorf("trigger %q: invalid webhook filter type %q", t.Name, t.FilterType)
		}
		// Clear schedule/bash-only fields.
		t.Cron, t.Script = "", ""
	default:
		return Trigger{}, fmt.Errorf("trigger %q: invalid type %q", t.Name, t.Type)
	}
	return t, nil
}

// NormalizeTriggers validates every trigger against the agents it may reference
// and returns the normalized list (input order preserved). Duplicate trigger
// names are rejected. agents is the fleet's (already-normalized) agent list.
func NormalizeTriggers(in []Trigger, agents []Agent, workflows ...Workflow) ([]Trigger, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > maxAutomationListLen {
		return nil, fmt.Errorf("too many triggers (%d, max %d)", len(in), maxAutomationListLen)
	}
	agentNames := make(map[string]struct{}, len(agents))
	for _, a := range agents {
		agentNames[a.Name] = struct{}{}
	}
	out := make([]Trigger, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		norm, err := NormalizeTrigger(raw, agentNames, workflows...)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[norm.Name]; dup {
			return nil, fmt.Errorf("duplicate trigger name %q", norm.Name)
		}
		seen[norm.Name] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

// OneLineCommand puts a pasted agent command on the one line the TUI and GUI
// command fields keep. A backslash-newline continuation joins its lines as the
// shell would, and other line breaks become spaces. Flattened alone, a
// continuation would leave `\ `, an escaped space, which the shell passes on
// as an argument of its own (codex then stops with "unexpected argument ' '",
// exit 2). A backslash that a backslash escapes is not a continuation.
func OneLineCommand(command string) string {
	out := make([]byte, 0, len(command))
	escaped := false // the previous byte is an unescaped backslash
	for i := 0; i < len(command); i++ {
		c := command[i]
		if escaped {
			escaped = false
			if c == '\n' || c == '\r' && strings.HasPrefix(command[i+1:], "\n") {
				out = out[:len(out)-1]
				if c == '\r' {
					i++
				}
				continue
			}
		} else if c == '\\' {
			escaped = true
		}
		out = append(out, c)
	}
	return strings.NewReplacer("\r\n", " ", "\n", " ").Replace(string(out))
}

// SubstituteAgentCommand expands the ${PROMPT} and ${SYS_PROMPT} placeholders in
// an agent command, replacing each with a SINGLE-QUOTE-ESCAPED value (any
// embedded ' becomes the close-escape-reopen sequence) so it is safe inside the
// single quotes the placeholders are expected to be wrapped in — as the default
// command (`... '${SYS_PROMPT}' '${PROMPT}'`) is. A prompt containing a quote or
// shell metacharacters therefore stays literal rather than injecting shell
// syntax. Wrapping a placeholder in single quotes is the caller's responsibility
// (the default does); an unquoted placeholder is not made safe.
//
// All placeholders expand in a single pass, so a ${PROMPT} appearing inside the
// substituted system-prompt text is not re-expanded.
func SubstituteAgentCommand(command, prompt, systemPrompt string) string {
	if command == codexAgentCommand && systemPrompt == "" {
		command = "codex -- '${PROMPT}'"
	}
	// A Codex -c value is TOML. Encode the string before escaping the outer
	// shell argument, including newlines and quotes in developer instructions.
	encoded, _ := json.Marshal(systemPrompt)
	r := strings.NewReplacer(
		"${SYS_PROMPT_TOML}", shellquote.EscapeSingle(string(encoded)),
		"${SYS_PROMPT}", shellquote.EscapeSingle(systemPrompt),
		"${PROMPT}", shellquote.EscapeSingle(prompt),
	)
	return r.Replace(command)
}
