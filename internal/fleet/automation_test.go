package fleet

import (
	"github.com/pelletier/go-toml/v2"
	"os/exec"
	"strings"
	"testing"
)

func TestNormalizeAgentDefaults(t *testing.T) {
	a, err := (FleetSettings{}).NormalizeAgent(Agent{Name: "  build  "})
	if err != nil {
		t.Fatalf("NormalizeAgent: %v", err)
	}
	if a.Name != "build" {
		t.Errorf("name = %q, want %q", a.Name, "build")
	}
	if a.Command == "" {
		t.Error("command was not defaulted")
	}
	if a.Backend != BackendDevcontainer {
		t.Errorf("backend = %q, want %q", a.Backend, BackendDevcontainer)
	}
}

func TestNormalizeAgentErrors(t *testing.T) {
	if _, err := (FleetSettings{}).NormalizeAgent(Agent{Name: "   "}); err == nil {
		t.Error("empty name: want error")
	}
	if _, err := (FleetSettings{}).NormalizeAgent(Agent{Name: "x", Backend: "nope"}); err == nil {
		t.Error("invalid backend: want error")
	}
}

// A Kubernetes agent stores its connection; no other agent keeps one.
func TestNormalizeAgentCluster(t *testing.T) {
	tests := []struct {
		name    string
		in      Agent
		want    DeployTarget
		wantErr string
	}{
		{"kubernetes keeps its cluster", Agent{Name: "a", Backend: BackendKubernetes, KubeCluster: " prod-eu "}, DeployTarget{Backend: BackendKubernetes, KubeCluster: "prod-eu"}, ""},
		{"kubernetes without a cluster", Agent{Name: "a", Backend: BackendKubernetes}, DeployTarget{}, "needs the cluster connection"},
		{"a cluster id is one word", Agent{Name: "a", Backend: BackendKubernetes, KubeCluster: "prod eu"}, DeployTarget{}, "not a cluster connection id"},
		{"devcontainer drops a stray cluster", Agent{Name: "a", Backend: BackendDevcontainer, KubeCluster: "prod-eu"}, DeployTarget{Backend: BackendDevcontainer}, ""},
		{"no backend is devcontainer", Agent{Name: "a", KubeCluster: "prod-eu"}, DeployTarget{Backend: BackendDevcontainer}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := (FleetSettings{}).NormalizeAgent(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("NormalizeAgent(%+v) error = %v, want %q", tt.in, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeAgent(%+v): %v", tt.in, err)
			}
			if got.DeployTarget() != tt.want {
				t.Fatalf("target = %+v, want %+v", got.DeployTarget(), tt.want)
			}
		})
	}
	// A record from before the Backend field runs on devcontainer.
	if got := (Agent{Name: "old"}).DeployTarget(); got != (DeployTarget{Backend: BackendDevcontainer}) {
		t.Fatalf("legacy agent target = %+v", got)
	}
}

func TestNormalizeAgentsDuplicate(t *testing.T) {
	_, err := (FleetSettings{}).NormalizeAgents([]Agent{{Name: "a"}, {Name: "a"}})
	if err == nil {
		t.Error("duplicate agent name: want error")
	}
	out, err := (FleetSettings{}).NormalizeAgents([]Agent{{Name: "a"}, {Name: "b"}})
	if err != nil {
		t.Fatalf("NormalizeAgents: %v", err)
	}
	if len(out) != 2 || out[0].Name != "a" || out[1].Name != "b" {
		t.Errorf("order not preserved: %+v", out)
	}
}

func TestNormalizeTriggerSchedule(t *testing.T) {
	agents := map[string]struct{}{"build": {}}
	tr, err := NormalizeTrigger(Trigger{
		Name:        "nightly",
		Type:        TriggerSchedule,
		AgentNames:  []string{"build"},
		Cron:        "0 0 * * *",
		WebhookName: "stale", // should be cleared
		Regex:       "stale",
	}, agents)
	if err != nil {
		t.Fatalf("NormalizeTrigger: %v", err)
	}
	if tr.WebhookName != "" || tr.Regex != "" {
		t.Errorf("webhook fields not cleared: %+v", tr)
	}
}

func TestNormalizeTriggerWebhook(t *testing.T) {
	agents := map[string]struct{}{"build": {}}

	// regex filter
	tr, err := NormalizeTrigger(Trigger{
		Name:        "wh",
		Type:        TriggerWebhook,
		AgentNames:  []string{"build"},
		WebhookName: "deploy",
		FilterType:  WebhookFilterRegex,
		Regex:       "push",
		Cron:        "0 0 * * *", // should be cleared
	}, agents)
	if err != nil {
		t.Fatalf("regex webhook: %v", err)
	}
	if tr.Cron != "" {
		t.Errorf("cron not cleared on webhook: %q", tr.Cron)
	}

	// jsonpath filter
	if _, err := NormalizeTrigger(Trigger{
		Name: "wh2", Type: TriggerWebhook, AgentNames: []string{"build"},
		WebhookName: "deploy", FilterType: WebhookFilterJSONPath, JSONPath: "$.action", JSONValue: "opened",
	}, agents); err != nil {
		t.Fatalf("jsonpath webhook: %v", err)
	}

	// bad regex
	if _, err := NormalizeTrigger(Trigger{
		Name: "bad", Type: TriggerWebhook, AgentNames: []string{"build"},
		WebhookName: "x", FilterType: WebhookFilterRegex, Regex: "(",
	}, agents); err == nil {
		t.Error("invalid regex: want error")
	}
}

func TestNormalizeTriggerBash(t *testing.T) {
	agents := map[string]struct{}{"build": {}}
	tr, err := NormalizeTrigger(Trigger{
		Name:        "poll",
		Type:        TriggerBash,
		AgentNames:  []string{"build"},
		Cron:        "*/5 * * * *",
		Script:      "  curl -sf https://example.com/q | grep -q ready  ",
		WebhookName: "stale", // webhook fields should be cleared
		Regex:       "stale",
		JSONPath:    "stale",
	}, agents)
	if err != nil {
		t.Fatalf("NormalizeTrigger bash: %v", err)
	}
	if tr.Script != "curl -sf https://example.com/q | grep -q ready" {
		t.Errorf("script not trimmed/kept: %q", tr.Script)
	}
	if tr.Cron != "*/5 * * * *" {
		t.Errorf("cron not kept: %q", tr.Cron)
	}
	if tr.WebhookName != "" || tr.Regex != "" || tr.JSONPath != "" {
		t.Errorf("webhook fields not cleared: %+v", tr)
	}

	// A schedule / webhook trigger must clear a stray Script (it is bash-only).
	sched, err := NormalizeTrigger(Trigger{
		Name: "s", Type: TriggerSchedule, AgentNames: []string{"build"}, Cron: "0 0 * * *", Script: "echo hi",
	}, agents)
	if err != nil {
		t.Fatalf("NormalizeTrigger schedule: %v", err)
	}
	if sched.Script != "" {
		t.Errorf("schedule trigger kept a script: %q", sched.Script)
	}
	wh, err := NormalizeTrigger(Trigger{
		Name: "w", Type: TriggerWebhook, AgentNames: []string{"build"},
		WebhookName: "deploy", FilterType: WebhookFilterRegex, Regex: "push", Script: "echo hi",
	}, agents)
	if err != nil {
		t.Fatalf("NormalizeTrigger webhook: %v", err)
	}
	if wh.Script != "" {
		t.Errorf("webhook trigger kept a script: %q", wh.Script)
	}
}

func TestTriggerTypeIsCron(t *testing.T) {
	for _, c := range []struct {
		typ  TriggerType
		want bool
	}{
		{TriggerSchedule, true},
		{TriggerBash, true},
		{TriggerWebhook, false},
		{"bogus", false},
	} {
		if got := c.typ.IsCron(); got != c.want {
			t.Errorf("%q.IsCron() = %v, want %v", c.typ, got, c.want)
		}
	}
}

func TestNormalizeTriggerErrors(t *testing.T) {
	agents := map[string]struct{}{"build": {}}
	bad := []Trigger{
		{Name: "", Type: TriggerSchedule, AgentNames: []string{"build"}, Cron: "* * * * *"},                                                       // empty name
		{Name: "x", Type: TriggerSchedule, AgentNames: nil, Cron: "* * * * *"},                                                                    // no agents
		{Name: "x", Type: TriggerSchedule, AgentNames: []string{"ghost"}, Cron: "* * * * *"},                                                      // unknown agent
		{Name: "x", Type: TriggerSchedule, AgentNames: []string{"build"}, Cron: "nope"},                                                           // bad cron
		{Name: "x", Type: "bogus", AgentNames: []string{"build"}},                                                                                 // bad type
		{Name: "x", Type: TriggerWebhook, AgentNames: []string{"build"}, WebhookName: ""},                                                         // empty webhook name
		{Name: "x", Type: TriggerWebhook, AgentNames: []string{"build"}, WebhookName: "w"},                                                        // missing filter type
		{Name: "x", Type: TriggerWebhook, AgentNames: []string{"build"}, WebhookName: "w", FilterType: WebhookFilterRegex, Regex: "("},            // bad regex
		{Name: "x", Type: TriggerWebhook, AgentNames: []string{"build"}, WebhookName: "w", FilterType: WebhookFilterJSONPath, JSONPath: "$.a..b"}, // malformed json path
		{Name: "x", Type: TriggerBash, AgentNames: []string{"build"}, Cron: "* * * * *", Script: ""},                                              // bash: empty script
		{Name: "x", Type: TriggerBash, AgentNames: []string{"build"}, Cron: "nope", Script: "true"},                                               // bash: bad cron
	}
	for i, tr := range bad {
		if _, err := NormalizeTrigger(tr, agents); err == nil {
			t.Errorf("case %d: want error, got nil for %+v", i, tr)
		}
	}
}

func TestNormalizeTriggersDuplicateAndRefs(t *testing.T) {
	agents := []Agent{{Name: "build", Backend: BackendDevcontainer}}
	_, err := NormalizeTriggers([]Trigger{
		{Name: "a", Type: TriggerSchedule, AgentNames: []string{"build"}, Cron: "* * * * *"},
		{Name: "a", Type: TriggerSchedule, AgentNames: []string{"build"}, Cron: "* * * * *"},
	}, agents)
	if err == nil {
		t.Error("duplicate trigger name: want error")
	}
}

func TestSubstituteAgentCommand(t *testing.T) {
	// Values are single-quote-escaped; placeholders are wrapped in single quotes
	// (as the default command is).
	got := SubstituteAgentCommand(`claude --system-prompt '${SYS_PROMPT}' '${PROMPT}'`, "do the thing", "be helpful")
	want := `claude --system-prompt 'be helpful' 'do the thing'`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// A ${PROMPT} that appears inside the system prompt text must not be
	// re-expanded by the prompt pass.
	got = SubstituteAgentCommand(`x '${SYS_PROMPT}' '${PROMPT}'`, "P", "has ${PROMPT}")
	want = `x 'has ${PROMPT}' 'P'`
	if got != want {
		t.Errorf("re-expansion guard: got %q, want %q", got, want)
	}

	// A single quote in the value is escaped so it can't break out of the
	// surrounding single quotes (and shell metacharacters stay literal).
	got = SubstituteAgentCommand(`claude '${PROMPT}'`, "it's; rm -rf /", "")
	want = `claude 'it'\''s; rm -rf /'`
	if got != want {
		t.Errorf("quote-escape: got %q, want %q", got, want)
	}
}

func TestCodexAutomationDefaultsAndArguments(t *testing.T) {
	f, err := AddAgent(FleetSettings{CodexMount: true}, Agent{Name: "build"})
	if err != nil {
		t.Fatal(err)
	}
	sys := "a'b\n\"${PROMPT}\" + $(id)"
	prompt := "do 'this'"
	cmdline := SubstituteAgentCommand(f.Agents[0].Command, prompt, sys)
	// Let the shell produce argv and parse the -c argument as Codex does.
	cmd := exec.Command("sh", "-c", `codex(){ printf '%s\000' "$@"; }; `+cmdline)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(string(out), "\x00")
	if len(args) != 5 || args[0] != "-c" || args[2] != "--" || args[3] != prompt {
		t.Fatal(args)
	}
	var config struct {
		Instructions string `toml:"developer_instructions"`
	}
	if err := toml.Unmarshal([]byte(args[1]), &config); err != nil || config.Instructions != sys {
		t.Fatalf("instructions %q, %v", config.Instructions, err)
	}
	if got := SubstituteAgentCommand(f.Agents[0].Command, "hello", ""); got != "codex -- 'hello'" {
		t.Fatal(got)
	}
	if got := (FleetSettings{CodexMount: true, ClaudeCodeMount: true}).DefaultAutomationCommand(); got != DefaultAgentCommand {
		t.Fatal(got)
	}
}

func TestOneLineCommand(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"codex --model gpt-6.2-astra \\\n  -c 'model_reasoning_effort=\"xhigh\"' \\\r\n  -- '${PROMPT}'", "codex --model gpt-6.2-astra   -c 'model_reasoning_effort=\"xhigh\"'   -- '${PROMPT}'"},
		{"a\\\nb", "ab"},
		{"a \\\n\\\n  b", "a   b"},
		{"cd x\nrun", "cd x run"},
		{"echo a\\\\\nb", "echo a\\\\ b"},
		{"echo a\\\\\\\nb", "echo a\\\\b"},
		{"no breaks \\ here", "no breaks \\ here"},
	} {
		if got := OneLineCommand(tc.in); got != tc.want {
			t.Errorf("OneLineCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
