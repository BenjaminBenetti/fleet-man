package bridge

import (
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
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
