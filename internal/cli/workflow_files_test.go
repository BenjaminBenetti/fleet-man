package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// sourceFleet has workflow triage, run by reader, started by nightly and by
// a bash trigger.
func sourceFleet() fleet.FleetSettings {
	return fleet.FleetSettings{
		Agents: []fleet.Agent{{Name: "reader", Command: "claude '${PROMPT}'", SystemPrompt: "Sort it.", Backend: fleet.BackendDevcontainer}},
		Workflows: []fleet.Workflow{{Name: "triage", EntryStage: "read", Stages: map[string]fleet.WorkflowStage{
			"read": {Agent: "reader", Inputs: map[string]string{"event": "run.trigger_payload"}},
		}}},
		Triggers: []fleet.Trigger{
			{Name: "nightly", Type: fleet.TriggerSchedule, Cron: "0 2 * * *", Workflow: "triage"},
			{Name: "queue", Type: fleet.TriggerBash, Cron: "*/5 * * * *", Script: "test -s queue", Workflow: "triage"},
		},
	}
}

func stubLoad(t *testing.T, s fleet.FleetSettings) {
	t.Helper()
	orig := loadAutomation
	t.Cleanup(func() { loadAutomation = orig })
	loadAutomation = func(context.Context, string) (fleet.FleetSettings, error) { return s, nil }
}

// A workflow exported from one fleet imports into another as the flags
// choose: the user's own agent runs its stages, one trigger is added paused
// under another name, the other is not added.
func TestWorkflowExportImportCLI(t *testing.T) {
	stubLoad(t, sourceFleet())
	file := filepath.Join(t.TempDir(), "triage.yaml")
	if out, err := runCLI(t, "workflow", "export", "alpha", "triage", "-o", file); err != nil || out != "" {
		t.Fatalf("export: %q %v", out, err)
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), "kind: fleet-workflow") || !strings.Contains(string(data), "script: test -s queue") {
		t.Fatalf("exported %q (%v)", data, err)
	}

	mine := fleet.FleetSettings{Agents: []fleet.Agent{{Name: "mine", Command: "true", Backend: fleet.BackendDevcontainer}}}
	stubLoad(t, mine)
	out, err := runCLI(t, "workflow", "import", "beta", file, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	want := "workflow triage: added\nagent reader: added\ntrigger nightly: added\ntrigger queue: added, paused\ndry run: nothing changed\n"
	if out != want {
		t.Errorf("dry run said\n%s\nwant\n%s", out, want)
	}

	gotFleet, result := stubMutate(t, mine)
	out, err = runCLI(t, "workflow", "import", "beta", file, "--name", "sorting", "--use", "reader=mine", "--pause-trigger", "nightly=nightly-sort", "--skip-trigger", "queue")
	if err != nil {
		t.Fatal(err)
	}
	want = "workflow sorting: added\nagent reader: runs as the fleet's mine\ntrigger nightly: added as nightly-sort, paused\ntrigger queue: not added\n"
	if *gotFleet != "beta" || out != want {
		t.Errorf("import into %q said\n%s\nwant\n%s", *gotFleet, out, want)
	}
	w, ok := fleet.FindWorkflow(result.Workflows, "sorting")
	if !ok || w.Stages["read"].Agent != "mine" || len(result.Agents) != 1 {
		t.Errorf("workflows %+v, agents %+v", result.Workflows, result.Agents)
	}
	if n, _ := fleet.FindTrigger(result.Triggers, "nightly-sort"); n.Workflow != "sorting" || !n.Disabled || len(result.Triggers) != 1 {
		t.Errorf("triggers %+v", result.Triggers)
	}

	for _, bad := range [][]string{
		{"--use", "reader"},
		{"--use", "reader=mine", "--add-agent", "reader"},
		{"--skip-trigger", "queue", "--add-trigger", "queue"},
		{"--skip-trigger", "=x"},
		{"--add-trigger", "hourly"},
	} {
		if _, err := runCLI(t, append([]string{"workflow", "import", "beta", file}, bad...)...); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}
