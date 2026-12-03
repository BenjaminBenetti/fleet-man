package bridge

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
)

func TestAnnouncedProcess(t *testing.T) {
	for _, argv := range [][]string{{"sleep", "60"}, {"sh", "-c", "exec sleep 60"}} {
		argv = announced(argv)
		cmd := exec.Command(argv[0], argv[1:]...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var s pidScanner
		buf := make([]byte, 7) // the sequence comes in pieces
		for deadline := time.Now().Add(10 * time.Second); s.found() == "" && time.Now().Before(deadline); {
			n, err := out.Read(buf)
			s.scan(buf[:n])
			if err != nil {
				break
			}
		}
		if got, want := s.found(), strconv.Itoa(cmd.Process.Pid); got != want {
			t.Errorf("%q: pid %q, want %s", argv, got, want)
		}
		if err := exec.Command("sh", "-c", "kill -HUP "+s.found()).Run(); err != nil {
			t.Error(err)
		}
		if err := cmd.Wait(); err == nil {
			t.Errorf("%q survived the hangup", argv)
		}
	}
}

func TestPidScannerGivesUp(t *testing.T) {
	var s pidScanner
	for range 100 {
		s.scan(make([]byte, 1<<10))
	}
	s.scan([]byte(pidSequence + "42\x07"))
	if s.found() != "" || s.head != nil {
		t.Errorf("found %q in output that is not the first", s.found())
	}
	for _, bad := range []string{"1", "0", "-5", "x", "4 2"} {
		var s pidScanner
		s.scan([]byte(pidSequence + bad + "\x07"))
		if s.found() != "" {
			t.Errorf("took %q for a process id", bad)
		}
	}
}

func TestQuestionTerminalGeneration(t *testing.T) {
	old, fresh := "c1", "c2"
	instance := &fleetgrpc.Instance{Name: "shared", ContainerId: &old, WorkflowRun: "r", Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING}
	b := &Bridge{link: &link{state: &fleetgrpc.State{Fleets: map[string]*fleetgrpc.Fleet{"f": {Instances: []*fleetgrpc.Instance{instance}}}}}}
	p := ptyParams{instanceRef: instanceRef{Fleet: "f", Instance: "shared"}, ContainerID: "c1", RunID: "r"}
	if !b.questionContainer(p) {
		t.Fatal("live question owner was refused")
	}
	instance.ContainerId = &fresh
	if b.questionContainer(p) {
		t.Fatal("reused instance name opened a replacement container")
	}
	instance.ContainerId, instance.WorkflowRun = &old, "new-run"
	if b.questionContainer(p) {
		t.Fatal("reassigned instance opened another run")
	}
}

func (d *fakeDaemon) ResolveWorkflowQuestion(_ context.Context, req *fleetgrpc.ResolveWorkflowQuestionRequest) (*fleetgrpc.ResolveWorkflowQuestionReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.resolveQuestion == nil {
		return &fleetgrpc.ResolveWorkflowQuestionReply{}, nil
	}
	return d.resolveQuestion(req), nil
}

type fixtureTerminalSource struct{}

func (fixtureTerminalSource) ID() string                        { return "fixture" }
func (fixtureTerminalSource) LegacyID(id string) bool           { return id == "episode" }
func (fixtureTerminalSource) AnyLiveScript() string             { return "false" }
func (fixtureTerminalSource) VisitScript(string, string) string { return "" }
func (fixtureTerminalSource) TargetScript(session, pane, rawID string) string {
	if session == "shared~verify-2" && pane == "%12" && rawID == "episode" {
		return "test -f /tmp/synthetic-episode"
	}
	return "false"
}

func TestQuestionAttachRechecksVisitAndSource(t *testing.T) {
	d := startDaemon(t)
	b, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	b.questionSources = questions.NewRegistry(fixtureTerminalSource{})
	container := "c1"
	p := ptyParams{instanceRef: instanceRef{Fleet: "alpha", Instance: "shared"}, ContainerID: container, RunID: "run", Stage: "verify", Round: 2,
		Session: "shared~verify-2", Pane: "%12", QuestionID: "fixture:episode"}
	b.link.state = &fleetgrpc.State{Fleets: map[string]*fleetgrpc.Fleet{"alpha": {Instances: []*fleetgrpc.Instance{
		{Name: "shared", WorkflowRun: "run", ContainerId: &container, Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING},
	}}}}
	b.svc.config = &fleetgrpc.Config{}
	var active atomic.Bool
	var calls atomic.Int32
	active.Store(true)
	d.mu.Lock()
	d.resolveQuestion = func(req *fleetgrpc.ResolveWorkflowQuestionRequest) *fleetgrpc.ResolveWorkflowQuestionReply {
		calls.Add(1)
		if active.Load() && req.GetFleet() == p.Fleet && req.GetRunId() == p.RunID && req.GetStage() == p.Stage && req.GetRound() == p.Round && req.GetQuestionId() == p.QuestionID {
			return &fleetgrpc.ResolveWorkflowQuestionReply{Instance: p.Instance, ContainerId: container, Session: p.Session, Pane: p.Pane}
		}
		return &fleetgrpc.ResolveWorkflowQuestionReply{}
	}
	d.mu.Unlock()
	argv, err := b.shellArgv(t.Context(), p, ptySize{})
	if err != nil || len(argv) != 3 || !strings.Contains(argv[2], "test -f /tmp/synthetic-episode") || !strings.Contains(argv[2], "attach-session -t '%12'") {
		t.Fatalf("target did not use the registered source's pane guard: %v %v", argv, err)
	}
	legacy := p
	legacy.QuestionID = "episode"
	if got := b.questionGuard(t.Context(), legacy); got != "test -f /tmp/synthetic-episode" {
		t.Fatalf("legacy episode did not resolve with its qualified source ID: %q", got)
	}
	reject := func(stale ptyParams) {
		t.Helper()
		if argv, err := b.shellArgv(t.Context(), stale, ptySize{}); !errors.Is(err, errQuestionEnded) || argv != nil {
			t.Fatalf("stale target returned a command: %v %v", argv, err)
		}
	}
	for _, change := range []func(*ptyParams){
		func(v *ptyParams) { v.QuestionID = "removed:episode" },
		func(v *ptyParams) { v.Stage, v.Round = "", 0 }, // old saved panel
	} {
		v := p
		change(&v)
		reject(v)
	}
	if calls.Load() != 2 {
		t.Fatalf("unregistered source or incomplete target contacted the daemon")
	}
	for _, change := range []func(*ptyParams){
		func(v *ptyParams) { v.Round++ },
		func(v *ptyParams) { v.Session = "shared~other-2" },
		func(v *ptyParams) { v.Pane = "%13" },
	} {
		v := p
		change(&v)
		reject(v)
	}
	active.Store(false)
	reject(p) // reconnect after the answer
}
