package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/agentdetect"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
	"github.com/creack/pty"
)

// The fixture agent owns a one-record mailbox. It changes open to closed on
// answer and records the root PID of the pane at open. It uses no other
// agent's hook, metadata, IDs, or capture markers.
type fixtureQuestionSource struct{ file string }

func (fixtureQuestionSource) ID() string { return "fixture" }

func (s fixtureQuestionSource) read() string {
	f := backend.ShellQuote(s.file)
	return "[ -f " + f + " ] && read -r raw visit session pane pid phase < " + f + " || exit 1\n"
}

const fixturePaneLive = `[ "$phase" = open ] &&
[ "$(tmux display-message -p -t "$pane" '#{session_name} #{pane_id} #{pane_pid}' 2>/dev/null)" = "$session $pane $pid" ]`

func (s fixtureQuestionSource) AnyLiveScript() string { return s.read() + fixturePaneLive }

func (s fixtureQuestionSource) VisitScript(dir, session string) string {
	return s.read() + "[ \"$visit\" = " + backend.ShellQuote(dir) + " ] && [ \"$session\" = " + backend.ShellQuote(session) + " ] || exit 0\n" +
		"phase_out=seen\nif " + fixturePaneLive + "; then phase_out=active; fi\nprintf '%s %s %s\\n' \"$raw\" \"$pane\" \"$phase_out\""
}

func (s fixtureQuestionSource) TargetScript(session, pane, id string) string {
	return s.read() + "[ \"$session $pane $raw\" = " + backend.ShellQuote(session+" "+pane+" "+id) + " ] && " + fixturePaneLive
}

func (s fixtureQuestionSource) signal(t *testing.T, b questionStub, inst *fleet.Instance, dir, session, pane, rawID, phase string) {
	t.Helper()
	pid, err := b.RunScript(inst.ContainerID, "tmux display-message -p -t "+backend.ShellQuote(pane)+" '#{pane_pid}'")
	if err != nil || strings.TrimSpace(pid) == "" {
		t.Fatal("fixture terminal", err)
	}
	if err := os.WriteFile(s.file, fmt.Appendf(nil, "%s %s %s %s %s %s\n", rawID, dir, session, pane, strings.TrimSpace(pid), phase), 0600); err != nil {
		t.Fatal(err)
	}
}

// Attach via the same existing-only tmux command as the GUI and observe
// the real client's destination. Return the argv to try again after answer.
func attachFixtureQuestion(t *testing.T, b questionStub, inst *fleet.Instance, target *fleetgrpc.ResolveWorkflowQuestionReply, guard string) []string {
	t.Helper()
	argv := tui.ShellCommandForGUIPane(nil, target.GetSession(), target.GetPane(), guard, 80, 24, false)
	cmd := b.ExecCommandQuiet(inst.WorkspaceDir, argv).Cmd
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	want := target.GetSession() + " " + target.GetPane()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got, err := b.RunScript(inst.ContainerID, "tmux list-clients -F '#{session_name} #{pane_id}'")
		if err == nil && strings.TrimSpace(got) == want {
			t.Logf("fixture PTY attached to visit session %s, pane %s", target.GetSession(), target.GetPane())
			return argv
		}
		if time.Now().After(deadline) {
			t.Fatalf("wanted tmux client on %s, got %q: %v", want, got, err)
		}
	}
}

// Register only the independent fixture and drive the production capture,
// tracker, workflow actor, GetWorkflowRun, Watch history and terminal resolver.
func TestWorkflowQuestionSourceLifecycle(t *testing.T) {
	r, b, inst, _ := questionWorkers(t, "fixture-shell")
	source := fixtureQuestionSource{file: filepath.Join(t.TempDir(), "signal")}
	sources := questions.NewRegistry(source)
	serviceFor := func(reg questions.Registry) *service {
		s := newServiceWithQuestionSources(reg)
		s.hub.backends = map[string]backend.Backend{backendCacheKey(inst): b}
		return s
	}
	svc := serviceFor(sources)
	pass := func() {
		t.Helper()
		if _, err := svc.advanceWorkflow(r); err != nil || r.Status != "running" {
			t.Fatalf("visit probe: %v %s", err, r.Failure)
		}
	}
	run := func(script string) string {
		t.Helper()
		out, err := b.RunScript(inst.ContainerID, script)
		if err != nil {
			t.Fatal("fixture backend", err)
		}
		return out
	}
	// Supply the regular concurrent tool and installed-script placeholders
	// in the stub, so the normal stats poll has nothing to provision.
	b.SetAgentTool(inst.ContainerID, string(state.AgentToolGemini))
	run(`mkdir -p "$HOME/.fleet/scripts"; touch "$HOME/.fleet/scripts/claude-state-hook.sh" "$HOME/.fleet/scripts/auggie-state-hook.sh"; chmod +x "$HOME"/.fleet/scripts/*-state-hook.sh`)
	tracker := func(s *service) *agentTracker {
		t.Helper()
		statsActivityPass(s.hub)
		drainHub(s.hub)
		return s.hub.agent
	}

	pass()
	a, peer := current(t, r, "a"), current(t, r, "b")
	session := workflowVisitSession(peer)
	pane := strings.TrimSpace(run("tmux display-message -p -t " + backend.ShellQuote("="+session+":") + " '#{pane_id}'"))
	const raw = "episode-2"
	key := source.ID() + ":" + raw
	req := &fleetgrpc.ResolveWorkflowQuestionRequest{Fleet: r.Fleet, RunId: r.ID, Stage: peer.Stage, Round: int32(peer.Round), QuestionId: key}
	resolve := func(s *service) *fleetgrpc.ResolveWorkflowQuestionReply {
		t.Helper()
		got, err := s.ResolveWorkflowQuestion(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// A manual terminal can own the row without owning a workflow visit.
	manual := strings.TrimSpace(run("tmux new-session -d -s manual -P -F '#{pane_id}'"))
	source.signal(t, b, inst, "-", "manual", manual, raw, "open")
	pass()
	if tr := tracker(svc); tr.Tool(inst.ContainerID) != state.AgentTool(source.ID()) || tr.State(inst.ContainerID) != agentdetect.StateWaitingForUser || len(r.Notifications) != 0 {
		t.Fatal("manual question lost its identity or leaked into the run")
	}
	row := svc.hub.runtime[runtimeKey(r.Fleet, inst.Name)]
	if row.GetAgentActivity() != fleetgrpc.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_USER || row.GetAgentTool() != fleetgrpc.AgentTool_AGENT_TOOL_UNSPECIFIED {
		t.Fatal("published runtime lost the question or attributed it to a production agent", row)
	}

	// A daemon without this capability has no probe or live marker.
	none := questions.NewRegistry()
	unsupported := serviceFor(none)
	if tr := tracker(unsupported); tr.State(inst.ContainerID) == agentdetect.StateWaitingForUser || tr.Tool(inst.ContainerID) != state.AgentToolGemini ||
		none.VisitScript(workflowVisitDir(peer), session) != "" || strings.Contains(backend.CaptureAllScriptWithQuestions(none), source.file) {
		t.Fatal("a missing source contributed activity or probe work")
	}

	source.signal(t, b, inst, workflowVisitDir(peer), session, pane, raw, "open")
	pass()
	pass()
	target := resolve(svc)
	if target.GetInstance() != inst.Name || target.GetContainerId() != inst.ContainerID || target.GetSession() != session || target.GetPane() != pane || resolve(unsupported).GetPane() != "" {
		t.Fatalf("wrong terminal/source: %v", target)
	}
	// Another window is selected in the asking session. Attaching merely by
	// its session name would put the user in that window.
	run("tmux new-window -t " + backend.ShellQuote("="+session+":"))
	if selected := strings.TrimSpace(run("tmux display-message -p -t " + backend.ShellQuote("="+session+":") + " '#{pane_id}'")); selected == pane {
		t.Fatal("fixture did not background the asking pane")
	}
	guard := sources.TargetScript(target.GetSession(), target.GetPane(), req.GetQuestionId())
	argv := attachFixtureQuestion(t, b, inst, target, guard)
	if len(a.Questions) != 0 || len(peer.Questions) != 1 || len(r.Notifications) != 1 || r.Notifications[0].QuestionID != key || r.Notifications[0].Message != "Waiting for user input" {
		t.Fatal("unexpected visit or notification", r.Notifications)
	}
	registered := svc
	svc = unsupported
	pass()
	if r.summary().GetWaitingForUser() || len(r.Notifications) != 1 {
		t.Fatal("removing the source left a live badge or discarded history")
	}
	svc = registered
	pass()
	if !r.summary().GetWaitingForUser() || len(r.Notifications) != 1 {
		t.Fatal("restoring the source replayed its notification")
	}
	st := snapshotStream{}
	if err := svc.GetWorkflowRun(&fleetgrpc.GetWorkflowRunRequest{Fleet: r.Fleet, RunId: r.ID}, &st); err != nil {
		t.Fatal(err)
	}
	var projected workflowRun
	if err := json.Unmarshal(st.buf, &projected); err != nil || !projected.summary().GetWaitingForUser() || len(projected.Visits[projected.Current["a"]].Questions) != 0 || projected.Visits[projected.Current["b"]].Questions[0].ID != key {
		t.Fatal("run/graph snapshot did not identify the asking visit", err)
	}
	// Restore the watcher from the journal, then observe the same episode.
	var err error
	r, err = readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc = serviceFor(sources)
	svc.setWorkflowNotes(r.notes(r.Notifications))
	pass()
	drainHub(svc.hub)
	notes := svc.hub.workflowNotes.GetNotifications()
	if len(notes) != 1 || notes[0].GetQuestionId() != key || notes[0].GetId() != r.ID+"/b/1/question/"+key {
		t.Fatal("lost or replayed the notification on restore", notes)
	}
	source.signal(t, b, inst, workflowVisitDir(peer), session, pane, raw, "closed")
	if resolve(svc).GetPane() != "" {
		t.Fatal("resolved after answer, before next probe")
	}
	var ended *exec.ExitError
	if err := b.ExecCommandQuiet(inst.WorkspaceDir, argv).Cmd.Run(); !errors.As(err, &ended) || ended.ExitCode() != 74 {
		t.Fatalf("previously resolved PTY accepted an expired episode: %v", err)
	}
	pass()
	if tr := tracker(svc); tr.State(inst.ContainerID) == agentdetect.StateWaitingForUser || tr.Tool(inst.ContainerID) != state.AgentToolGemini || r.summary().GetWaitingForUser() || len(r.Notifications) != 1 {
		t.Fatal("answer did not clear precisely the live indicators")
	}
	source.signal(t, b, inst, workflowVisitDir(peer), session, pane, "another", "open")
	pass()
	req.QuestionId = source.ID() + ":another"
	if got := resolve(svc); got.GetPane() != pane {
		t.Fatal("new fixture episode didn't resolve", got)
	}
	run("tmux kill-session -t =" + backend.ShellQuote(session) + " && tmux new-session -d -s " + backend.ShellQuote(session))
	if resolve(svc).GetPane() != "" {
		t.Fatal("reused terminal name matched a dead owner")
	}
	pass()
	if r.summary().GetWaitingForUser() || len(r.Notifications) != 2 {
		t.Fatal("expired target lost history or left a live question")
	}
}
