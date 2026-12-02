package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/backendtest"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Two optional variables tie the GUI's proof to this test.
// FLEET_WORKFLOW_E2E_DEFINITION names a definition as the GUI saved it (the
// protojson of a fleetgrpc.Workflow), run instead of
// plan/examples/visit-requests.yaml; FLEET_WORKFLOW_E2E_RUNS names a folder
// that gets each finished run as GetWorkflowRun serves it.
const (
	envE2EDefinition = "FLEET_WORKFLOW_E2E_DEFINITION"
	envE2ERuns       = "FLEET_WORKFLOW_E2E_RUNS"
)

// e2eWorkflow is the definition the end-to-end test runs.
func e2eWorkflow(t *testing.T) fleet.Workflow {
	t.Helper()
	path := os.Getenv(envE2EDefinition)
	if path == "" {
		return visitWorkflow(t, "")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var pw fleetgrpc.Workflow
	if err := protojson.Unmarshal(data, &pw); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	w := protoconv.WorkflowsFromProto([]*fleetgrpc.Workflow{&pw})[0]
	if err := w.Validate([]fleet.Agent{coordinatorAgent}); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	t.Logf("running the definition in %s", path)
	return w
}

// keepRun writes a finished run as the GUI's run view gets it.
func keepRun(t *testing.T, r *workflowRun) {
	t.Helper()
	dir := os.Getenv(envE2ERuns)
	if dir == "" {
		return
	}
	var st snapshotStream
	if err := (&service{}).GetWorkflowRun(&fleetgrpc.GetWorkflowRunRequest{Fleet: r.Fleet, RunId: r.ID}, &st); err != nil {
		t.Fatal(err)
	}
	name := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()) + ".json"
	if err := os.WriteFile(filepath.Join(dir, name), st.buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

// argv runs an agent command with a stand-in for claude that prints the
// arguments it got, as the shell in the instance would pass them.
func argv(t *testing.T, command string) []string {
	t.Helper()
	out, err := exec.Command("bash", "-c", `claude() { printf '%s\0' "$@"; }; `+command).Output()
	if err != nil {
		t.Fatalf("%v: %s", err, command)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// Two stages of one reusable agent are told their own instructions; only the
// deciding one is told the cases. The trigger's prompt comes first and the
// agent's system prompt is passed as it is, quotes and newlines included.
func TestWorkflowVisitPromptLayers(t *testing.T) {
	w := visitWorkflow(t, "")
	s := w.Stages["classify"]
	s.Prompt = "Read the visitor's request; say \"why\" in one line.\nKeep $(printf marker) and `printf example` verbatim.\n"
	w.Stages["classify"] = s
	r := decisionRun(w, `{"message":"$(printf payload_marker) 'quoted'"}`)
	r.Prompt = "Triggered by \"form\" at 'noon'.\nSecond line."
	classify := current(t, r, "classify")
	r.published(classify, []byte(`{"next_step":"book"}`))
	schedule := current(t, r, "schedule_visit")
	ag := r.Agents["coordinator"]

	lead := func(v *workflowVisit) string {
		return fmt.Sprintf("%s\nWorkflow %q, stage %q, round %d. Read your named inputs at /v/input.json. Write one complete JSON object to a temporary sibling of /v/output.json and publish it by atomic rename.", r.Prompt, r.Workflow, v.Stage, v.Round)
	}
	got := map[string]string{}
	for _, v := range []*workflowVisit{classify, schedule} {
		prompt, brief := workflowVisitPrompt(r, v, "/v/input.json", "/v/output.json", "/v/context.json")
		if !strings.HasPrefix(prompt, lead(v)+"\n\nInstructions for this stage:\n") || !strings.HasSuffix(prompt, "\n\n(/v/context.json holds these instructions as JSON.)") {
			t.Fatalf("%s prompt:\n%s", v.Stage, prompt)
		}
		if brief.Instructions != strings.TrimSpace(w.Stages[v.Stage].Prompt) {
			t.Errorf("%s instructions %q", v.Stage, brief.Instructions)
		}
		args := argv(t, fleet.SubstituteAgentCommand(ag.Command, prompt, ag.SystemPrompt))
		if !reflect.DeepEqual(args, []string{"--system-prompt", ag.SystemPrompt, prompt}) {
			t.Fatalf("%s argv %q", v.Stage, args)
		}
		got[v.Stage] = prompt
	}
	for _, want := range []string{"Keep $(printf marker) and `printf example` verbatim.", `Set the string field "next_step"`, "If you choose it, Fleet runs stage ask_for_details next.", "If you choose it, the run ends as succeeded."} {
		if !strings.Contains(got["classify"], want) {
			t.Errorf("classify is not told %q", want)
		}
	}
	for _, other := range []string{"Read the visitor's request", "next_step", "ask_for_details", "printf payload_marker"} {
		if strings.Contains(got["schedule_visit"], other) {
			t.Errorf("schedule_visit is told %q:\n%s", other, got["schedule_visit"])
		}
	}
	if strings.Contains(got["classify"], "Propose two visit slots") || strings.Contains(got["classify"], "printf payload_marker") {
		t.Error("classify is told another stage's instructions or the payload")
	}

	// A stage with neither instructions nor a decision is told what it always was.
	plain := &workflowRun{Workflow: "Digest", Definition: fleet.Workflow{Stages: map[string]fleet.WorkflowStage{"digest": {Agent: "checksum"}}}}
	v := &workflowVisit{Stage: "digest", Round: 1}
	prompt, brief := workflowVisitPrompt(plain, v, "/in", "/out", "/ctx")
	if want := "\nWorkflow \"Digest\", stage \"digest\", round 1. Read your named inputs at /in. Write one complete JSON object to a temporary sibling of /out and publish it by atomic rename."; prompt != want || brief.Text() != "" {
		t.Fatalf("plain stage prompt %q", prompt)
	}
}

// The real launch, on a stub backend whose containers are folders on this
// host: inputs and context.json are delivered, the command starts in tmux,
// its published result routes the run. One agent reads ${PROMPT}; the other is
// a custom command that reads $FLEET_WORKFLOW_CONTEXT instead.
func TestWorkflowDecisionLaunchesOnlyTheChosenBranch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the stub's commands run on this host; the launch script needs Linux tools")
	}
	for _, tool := range []string{"tmux", "python3", "bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	demo, err := filepath.Abs(filepath.Join("..", "..", "plan", "examples", "demo", "stage.py"))
	if err != nil {
		t.Fatal(err)
	}
	// A stand-in for claude that keeps its arguments and answers from the prompt.
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "claude"), []byte(`#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
prompt = args[-1]
out = os.environ["FLEET_WORKFLOW_OUTPUT"]
json.dump(args, open(os.path.join(os.path.dirname(out), "argv.json"), "w"))
result = {"seen": "Set the string field" in prompt}
if 'Set the string field "next_step"' in prompt:
    result["next_step"] = "clarify"
json.dump(result, open(out + ".tmp", "w"))
os.replace(out + ".tmp", out)
`), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, command, payload, branch string
	}{
		{"prompt", "PATH=" + fake + ":$PATH " + fleet.DefaultAgentCommand, `{"message":"hi"}`, "ask_for_details"},
		{"context file", "python3 " + demo + " coordinator", readInput(t, "visit-book.json"), "schedule_visit"},
		{"context file clarify", "python3 " + demo + " coordinator", readInput(t, "visit-clarify.json"), "ask_for_details"},
		{"context file archive", "python3 " + demo + " coordinator", readInput(t, "visit-archive.json"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := coordinatorAgent
			agent.Command = tc.command
			r, dirs := launchOnStub(t, agent, tc.payload)
			if r.Status != "succeeded" {
				t.Fatalf("run %s: %s; visits %v", r.Status, r.Failure, stagesOf(r))
			}
			want := []string{"classify", tc.branch}
			if tc.branch == "" {
				want = want[:1]
			}
			if got := stagesOf(r); !reflect.DeepEqual(got, want) {
				t.Fatalf("visits %v", got)
			}
			if tc.branch == "" {
				// archive finishes the run: neither case's stage starts.
				if got := r.skippedStages(); !reflect.DeepEqual(got, []string{"ask_for_details", "schedule_visit"}) || r.Visits[0].Decision != "archive" {
					t.Fatalf("archive: skipped %v, decided %q", got, r.Visits[0].Decision)
				}
			}
			for _, v := range r.Visits {
				var ctx workflowContext
				data, err := os.ReadFile(filepath.Join(dirs[v.Instance], "context.json"))
				if err != nil || json.Unmarshal(data, &ctx) != nil {
					t.Fatalf("context.json of %s: %v", v.Stage, err)
				}
				if ctx.Stage != v.Stage || ctx.Instructions != strings.TrimSpace(r.Definition.Stages[v.Stage].Prompt) || (ctx.Decision != nil) != (v.Stage == "classify") {
					t.Errorf("%s context %+v", v.Stage, ctx)
				}
				input, _ := os.ReadFile(filepath.Join(dirs[v.Instance], "input.json"))
				if bytes.Contains(input, []byte("Instructions")) || !bytes.Contains(input, []byte(`"request"`)) {
					t.Errorf("%s input.json mixes in instructions: %s", v.Stage, input)
				}
			}
			if tc.branch == "" {
				return
			}
			branch := r.Visits[1]
			switch tc.name {
			case "prompt":
				var args []string
				data, _ := os.ReadFile(filepath.Join(dirs[r.Visits[0].Instance], "argv.json"))
				if json.Unmarshal(data, &args) != nil || len(args) != 3 || args[1] != agent.SystemPrompt || !strings.Contains(args[2], "Handle the visit request from the website form.\nWorkflow") || !strings.Contains(args[2], "Book it only when it gives both") {
					t.Fatalf("classify argv %q", args)
				}
				data, _ = os.ReadFile(filepath.Join(dirs[branch.Instance], "argv.json"))
				if json.Unmarshal(data, &args) != nil || args[1] != agent.SystemPrompt || strings.Contains(args[2], "next_step") || !strings.Contains(args[2], "Write a short, friendly reply") {
					t.Fatalf("branch argv %q", args)
				}
			default:
				var out map[string]any
				if err := json.Unmarshal(branch.Output, &out); err != nil {
					t.Fatal(err)
				}
				if out["stage"] != tc.branch || out["instructions"] != strings.SplitN(r.Definition.Stages[tc.branch].Prompt, "\n", 2)[0] {
					t.Fatalf("branch output %s", branch.Output)
				}
				var decided map[string]any
				_ = json.Unmarshal(r.Visits[0].Output, &decided)
				if !strings.HasPrefix(fmt.Sprint(decided["then"]), "Fleet runs stage "+tc.branch) {
					t.Fatalf("classify output %s", r.Visits[0].Output)
				}
			}
		})
	}
}

func readInput(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "plan", "examples", "inputs", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// launchOnStub runs Visit requests to its end on a stub backend, doing what
// the create job would for each visit: an instance on one stub container.
func launchOnStub(t *testing.T, agent fleet.Agent, payload string) (*workflowRun, map[string]string) {
	t.Helper()
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	stub := backendtest.NewStub(t)
	workspace := t.TempDir()
	up, err := stub.Up(workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := newService()
	svc.hub.backends = map[string]backend.Backend{backendCacheKeyFor(fleet.BackendDevcontainer, up.ContainerID): stub}
	// The stub's container paths are this host's.
	origWrite, origReap := writeAutomationEventFile, reapAutomationInstance
	writeAutomationEventFile = func(_ *fleet.Instance, path string, data []byte) error { return os.WriteFile(path, data, 0o600) }
	reapAutomationInstance = func(_ *service, fleetName, name string) error {
		return state.Update(func(st *state.State) error {
			f := st.Fleets[fleetName]
			for i, inst := range f.Instances {
				if inst.Name == name {
					f.Instances = append(f.Instances[:i], f.Instances[i+1:]...)
					break
				}
			}
			return nil
		})
	}
	t.Cleanup(func() { writeAutomationEventFile, reapAutomationInstance = origWrite, origReap })

	w := e2eWorkflow(t)
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Agents: []fleet.Agent{agent}, Workflows: []fleet.Workflow{w}}}}}); err != nil {
		t.Fatal(err)
	}
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	r := decisionRun(w, payload)
	r.ID = hex.EncodeToString(nonce[:])
	r.Agents = map[string]fleet.Agent{agent.Name: agent}
	for _, v := range r.Visits {
		v.Instance = fmt.Sprintf("wf-%s-1", r.ID)
	}
	dirs := map[string]string{}
	t.Cleanup(func() {
		for _, d := range dirs {
			_ = os.RemoveAll(d)
		}
	})
	deadline := time.Now().Add(60 * time.Second)
	for {
		for _, v := range r.Visits {
			if v.Status != "pending" {
				continue
			}
			dirs[v.Instance] = workflowVisitDir(v)
			if err := state.Update(func(st *state.State) error {
				return st.Fleets["alpha"].AddInstance(&fleet.Instance{Name: v.Instance, Status: fleet.StatusRunning, Backend: fleet.BackendDevcontainer, ContainerID: up.ContainerID, WorkspaceDir: workspace, WorkflowRun: r.ID, Automated: true, CreatedAt: time.Now()})
			}); err != nil {
				t.Fatal(err)
			}
			v.Status = "creating"
		}
		done, err := svc.advanceWorkflow(r)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			keepRun(t, r)
			return r, dirs
		}
		if time.Now().After(deadline) {
			t.Fatalf("run still %s after 60s: %+v", r.Status, r.Visits)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
