package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/backendtest"
	"github.com/BenjaminBenetti/fleet-man/internal/claudequestion"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// TestWorkflowQuestionHookProcess is the hook entry point of the fixture
// shells below. Its parent is a synthetic shell named claude.
func TestWorkflowQuestionHookProcess(t *testing.T) {
	if event := os.Getenv("FLEET_TEST_QUESTION_EVENT"); event != "" {
		claudequestion.Record(event, os.Stdin)
		os.Exit(0)
	}
}

type questionStub struct {
	*backendtest.Stub
	stateDir string
}

func (b questionStub) RunScript(id, script string) (string, error) {
	return b.Stub.RunScript(id, "export FLEET_MAN_STATE_DIR="+backend.ShellQuote(b.stateDir)+"\n"+script)
}

// The stub executes on the host. Its tmux socket and HOME are already
// private; confine the regular state glob and hook state to this fixture too.
func (b questionStub) CaptureAllSessions(id, script string) backend.AllSessions {
	script = strings.Replace(script, "in /tmp/fleet-man/*-state;", "in "+backend.ShellQuote(b.stateDir)+"/*-state;", 1)
	return b.Stub.CaptureAllSessions(id, "export FLEET_MAN_STATE_DIR="+backend.ShellQuote(b.stateDir)+"\n"+script)
}

func questionWorkers(t *testing.T, shell string) (*workflowRun, questionStub, *fleet.Instance, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the synthetic process identity uses Linux procfs")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	r := notifyRun(t, strings.ReplaceAll(sharedWorkflowYAML, "agent: cloud", "agent: worker"))
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	r.ID = hex.EncodeToString(nonce[:])
	r.Visits, r.Current = nil, make(map[string]int)
	r.ready("", nil)
	scratch := t.TempDir()
	b := questionStub{backendtest.NewStub(t), filepath.Join(scratch, "state")}
	up, err := b.Up(scratch, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(scratch, shell)
	if err := os.Symlink("/bin/sh", fixture); err != nil {
		t.Fatal(err)
	}
	worker := sharedWorker
	worker.Command = backend.ShellQuote(fixture) + " -i"
	r.Agents[worker.Name] = worker
	a := current(t, r, "a")
	inst := &fleet.Instance{Name: a.Instance, WorkflowRun: r.ID, Status: fleet.StatusRunning, ContainerID: up.ContainerID,
		WorkspaceDir: scratch, Backend: fleet.BackendDevcontainer, Automated: true}
	if err := state.Update(func(st *state.State) error { return st.Fleets[r.Fleet].AddInstance(inst) }); err != nil {
		t.Fatal(err)
	}
	originalWrite := writeAutomationEventFile
	writeAutomationEventFile = func(_ *fleet.Instance, path string, data []byte) error {
		return os.WriteFile(path, data, 0600)
	}
	t.Cleanup(func() {
		writeAutomationEventFile = originalWrite
		if last, err := readWorkflowRun(r.ID); err == nil {
			r = last
		}
		for _, v := range r.Visits {
			_ = os.RemoveAll(workflowVisitDir(v))
		}
	})
	return r, b, inst, fixture
}

// Launch both visits on Fleet's stub backend with real, private tmux and
// interactive fixture shells. Run the normal journal actor without a Watch
// subscriber. The only events are synthetic hook payloads.
func TestWorkflowQuestionJournalAndSummary(t *testing.T) {
	r, b, inst, fixture := questionWorkers(t, "claude")
	scratch := inst.WorkspaceDir
	a, peer := current(t, r, "a"), current(t, r, "b")
	newSvc := func() *service {
		s := newService()
		s.hub.backends = map[string]backend.Backend{backendCacheKey(inst): b}
		return s
	}
	svc := newSvc()
	pass := func() {
		t.Helper()
		if _, err := svc.advanceWorkflow(r); err != nil || r.Status != "running" {
			t.Fatalf("actor pass: %v, status %s: %s", err, r.Status, r.Failure)
		}
	}
	pass()
	if a.Status != "running" || peer.Status != "running" || a.Instance != peer.Instance {
		t.Fatalf("visits %v / %v", a, peer)
	}

	run := func(command string) string {
		t.Helper()
		out, err := b.RunScript(inst.ContainerID, command)
		if err != nil {
			t.Fatalf("fixture: %v: %s", err, out)
		}
		return out
	}
	run("tmux new-session -d -s manual " + backend.ShellQuote("exec "+backend.ShellQuote(fixture)+" -i"))
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	fire := func(session, event, toolID string) {
		t.Helper()
		n++
		done := filepath.Join(scratch, fmt.Sprintf("done-%d", n))
		payload, err := json.Marshal(map[string]any{
			"session_id": "fixture-" + session, "hook_event_name": event, "tool_name": "AskUserQuestion", "tool_use_id": toolID,
			"tool_input": map[string]any{"questions": "private-synthetic-question"}, "tool_response": "private-synthetic-answer",
		})
		if err != nil {
			t.Fatal(err)
		}
		command := "printf %s " + backend.ShellQuote(string(payload)) + " | FLEET_TEST_QUESTION_EVENT=" + event + " " +
			backend.ShellQuote(binary) + " -test.run='^TestWorkflowQuestionHookProcess$' && touch " + backend.ShellQuote(done)
		target := backend.ShellQuote("=" + session + ":")
		run("tmux send-keys -t " + target + " -l -- " + backend.ShellQuote(command) + " && tmux send-keys -t " + target + " Enter")
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(done); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("synthetic hook did not finish in", session)
			}
		}
	}
	reqFor := func(v *workflowVisit) *fleetgrpc.ResolveWorkflowQuestionRequest {
		t.Helper()
		if len(v.Questions) != 1 {
			t.Fatalf("got %d live questions in %s; want one", len(v.Questions), v.Stage)
		}
		return &fleetgrpc.ResolveWorkflowQuestionRequest{Fleet: r.Fleet, RunId: r.ID, Stage: v.Stage, Round: int32(v.Round), QuestionId: v.Questions[0].ID}
	}
	resolve := func(req *fleetgrpc.ResolveWorkflowQuestionRequest) *fleetgrpc.ResolveWorkflowQuestionReply {
		t.Helper()
		got, err := svc.ResolveWorkflowQuestion(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	checkNotes := func(count int) {
		t.Helper()
		kept, err := readWorkflowRun(r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(kept.Notifications) != count || kept.summary().GetNotifications() != int32(count) {
			t.Fatalf("journal has %d notifications, want %d", len(kept.Notifications), count)
		}
		b, err := json.Marshal(kept)
		if err != nil || strings.Contains(string(b), "private-synthetic-") {
			t.Fatal("private content in journal", err)
		}
	}
	as, bs := workflowVisitSession(a), workflowVisitSession(peer)
	fire("manual", "PreToolUse", "one")
	fire(as, "PreToolUse", "one")
	fire(as, "PreToolUse", "one")
	pass()
	checkNotes(1)
	if !r.summary().GetWaitingForUser() || len(peer.Questions) != 0 {
		t.Fatal("question was not isolated to stage a")
	}
	req := reqFor(a)
	if got := resolve(req); got.GetInstance() != a.Instance || got.GetSession() != as || got.GetPane() != a.Questions[0].Pane || got.GetContainerId() != inst.ContainerID {
		t.Fatalf("wrong terminal for a: %v", got)
	}
	// A daemon upgraded with an unanswered pre-qualification episode keeps
	// the original notification/read ID and can resolve either ID spelling.
	raw, ok := strings.CutPrefix(req.QuestionId, (claudequestion.Source{}).ID()+":")
	if !ok {
		t.Fatal("Claude episode lacks its source")
	}
	r.Notifications[0].QuestionID, a.Questions[0].ID = raw, raw
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	svc = newSvc()
	svc.setWorkflowNotes(r.notes(r.Notifications))
	pass()
	checkNotes(1)
	if a.Questions[0].ID != raw || resolve(req).GetPane() == "" || resolve(reqFor(a)).GetPane() == "" ||
		r.notes(r.Notifications)[0].GetId() != r.ID+"/a/1/question/"+raw {
		t.Fatal("upgrade changed a live legacy question or its read key")
	}
	changeContainer := func(id string) {
		t.Helper()
		if err := state.Update(func(st *state.State) error {
			findInstance(st, r.Fleet, a.Instance).ContainerID = id
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	changeContainer("rebuilt-fixture")
	if resolve(req).GetPane() != "" {
		t.Fatal("old question matched a replacement instance")
	}
	changeContainer(inst.ContainerID)
	fire(bs, "PreToolUse", "one")
	fire(as, "PostToolUse", "one")
	if resolve(req).GetPane() != "" {
		t.Fatal("answered question resolved between polls")
	}
	// A quick second episode occurs in a between probes.
	fire(as, "PreToolUse", "two")
	fire(as, "PostToolUseFailure", "two")
	pass()
	checkNotes(3)
	if len(a.Questions) != 0 || !r.summary().GetWaitingForUser() {
		t.Fatal("answer in a must not clear b")
	}
	br := reqFor(peer)
	if got := resolve(br); got.GetSession() != bs || got.GetPane() != peer.Questions[0].Pane {
		t.Fatalf("wrong terminal for b: %v", got)
	}

	// Re-read the journal and restore Watch's initial history exactly as
	// the daemon does, without starting a background reconciliation loop.
	r, err = readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, peer = current(t, r, "a"), current(t, r, "b")
	svc = newSvc()
	svc.setWorkflowNotes(r.notes(r.Notifications))
	pass()
	checkNotes(3)
	drainHub(svc.hub)
	if got := svc.hub.workflowNotes.GetNotifications(); len(got) != 3 || !strings.Contains(got[0].GetId(), "/question/") {
		t.Fatalf("restored notifications %v", got)
	}
	// A replacement tmux session of the same name cannot receive the click.
	run("tmux kill-session -t =" + backend.ShellQuote(bs) + " && tmux new-session -d -s " + backend.ShellQuote(bs))
	if resolve(br).GetPane() != "" {
		t.Fatal("old episode resolved to replacement session")
	}
	pass()
	checkNotes(3)
	if len(peer.Questions) != 0 || r.summary().GetWaitingForUser() {
		t.Fatal("disappeared terminal left a live question")
	}
	// Returning starts a new visit. Its own question has a new target.
	r.published(a, []byte("{}"))
	r.published(peer, []byte("{}"))
	r.published(current(t, r, "join"), []byte(`{"decision":"reject"}`))
	pass()
	again := current(t, r, "a")
	if again.Round != 2 || again.Instance != a.Instance {
		t.Fatalf("return visit %+v", again)
	}
	fire(workflowVisitSession(again), "PreToolUse", "one")
	pass()
	checkNotes(4)
	if resolve(req).GetPane() != "" || resolve(reqFor(again)).GetSession() != workflowVisitSession(again) {
		t.Fatal("return crossed visit identity")
	}
	fire(workflowVisitSession(again), "SessionEnd", "")
	pass()
	if r.summary().GetWaitingForUser() {
		t.Fatal("session end left a live badge")
	}
	checkNotes(4)
	// A second registered source can issue the *same* opaque ID as an
	// actual Claude hook in this very visit. Each retains its own pane.
	fire(workflowVisitSession(again), "PreToolUse", "collision")
	pass()
	real := reqFor(again)
	raw, _ = strings.CutPrefix(real.QuestionId, (claudequestion.Source{}).ID()+":")
	other := fixtureQuestionSource{file: filepath.Join(t.TempDir(), "signal")}
	sources := questions.NewRegistry(claudequestion.Source{}, other)
	svc = newServiceWithQuestionSources(sources)
	svc.hub.backends = map[string]backend.Backend{backendCacheKey(inst): b}
	session := workflowVisitSession(again)
	secondPane := strings.TrimSpace(run("tmux split-window -d -P -F '#{pane_id}' -t " + backend.ShellQuote("="+session+":")))
	other.signal(t, b, inst, workflowVisitDir(again), session, secondPane, raw, "open")
	pass()
	checkNotes(6)
	otherReq := &fleetgrpc.ResolveWorkflowQuestionRequest{Fleet: r.Fleet, RunId: r.ID, Stage: again.Stage, Round: int32(again.Round), QuestionId: other.ID() + ":" + raw}
	realPane := resolve(real).GetPane()
	if len(again.Questions) != 2 || realPane == "" || realPane == secondPane || resolve(otherReq).GetPane() != secondPane {
		t.Fatal("the two sources sharing a raw ID did not resolve to their own panes")
	}
	fire(session, "PostToolUse", "collision")
	pass()
	checkNotes(6)
	if resolve(real).GetPane() != "" || resolve(otherReq).GetPane() != secondPane || len(again.Questions) != 1 {
		t.Fatal("answering Claude closed a different source's question")
	}
}
