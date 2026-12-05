package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Stopping a run leaves a request for its actor, whose next pass cancels the
// unfinished stages and destroys the run's instances. A run that is over
// stays as it ended.
func TestStopWorkflowRun(t *testing.T) {
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	r := reviewFixture(t)
	r.Fleet = "alpha"
	v := r.Visits[0]
	v.Status = "running"
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	inst := &fleet.Instance{Name: v.Instance, WorkflowRun: r.ID, Status: fleet.StatusRunning}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}}}}); err != nil {
		t.Fatal(err)
	}
	s := newService()
	// The test plays the run's actor: the handler must not start one.
	s.workflowWorkers = map[string]bool{r.ID: true}
	defer func(orig func(*service, string, string) error, wait time.Duration) {
		reapAutomationInstance, workflowStopWait = orig, wait
	}(reapAutomationInstance, workflowStopWait)
	var reaped []string
	reapAutomationInstance = func(_ *service, _, name string) error { reaped = append(reaped, name); return nil }
	workflowStopWait = 50 * time.Millisecond
	ctx := context.Background()

	if _, err := s.StopWorkflowRun(ctx, &fleetgrpc.StopWorkflowRunRequest{Fleet: "beta", RunId: r.ID}); status.Code(err) != codes.NotFound {
		t.Fatalf("another fleet's run: %v", err)
	}
	if _, err := s.StopWorkflowRun(ctx, &fleetgrpc.StopWorkflowRunRequest{Fleet: "alpha", RunId: "../x"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a bad id: %v", err)
	}
	reply, err := s.StopWorkflowRun(ctx, &fleetgrpc.StopWorkflowRunRequest{Fleet: "alpha", RunId: r.ID})
	if err != nil || reply.GetStatus() != "stopping" {
		t.Fatalf("before the actor's pass: %v, %v", reply, err)
	}
	if _, err := os.Stat(workflowStopPath(r.ID)); err != nil {
		t.Fatal("no stop request left for the actor", err)
	}

	pass, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.advanceWorkflow(pass); err != nil {
		t.Fatal(err)
	}
	after, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "stopped" || after.Finished == nil {
		t.Fatalf("run %s, finished %v", after.Status, after.Finished)
	}
	for _, visit := range after.Visits {
		if visit.Finished == nil || visit.Status != "cancelled" && visit.Status != "succeeded" {
			t.Fatalf("visit %s is %s", visit.Stage, visit.Status)
		}
	}
	if len(reaped) == 0 || reaped[0] != v.Instance {
		t.Fatalf("reaped %v, want %s", reaped, v.Instance)
	}
	if _, err := os.Stat(workflowStopPath(r.ID)); !os.IsNotExist(err) {
		t.Fatal("the stop request stayed", err)
	}

	reply, err = s.StopWorkflowRun(ctx, &fleetgrpc.StopWorkflowRunRequest{Fleet: "alpha", RunId: r.ID})
	if err != nil || reply.GetStatus() != "stopped" {
		t.Fatalf("stopping it again: %v, %v", reply, err)
	}
	if _, err := os.Stat(workflowStopPath(r.ID)); !os.IsNotExist(err) {
		t.Fatal("a stop request for a run that is over", err)
	}
}

// The handler reports the stop once the run's actor made it.
func TestStopWorkflowRunWaitsForTheActor(t *testing.T) {
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	r := reviewFixture(t)
	r.Fleet = "alpha"
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha"}}}); err != nil {
		t.Fatal(err)
	}
	s := newService()
	s.workflowWorkers = map[string]bool{r.ID: true}
	go func() {
		for {
			if _, err := os.Stat(workflowStopPath(r.ID)); err == nil {
				pass, _ := readWorkflowRun(r.ID)
				_ = stopRequested(pass)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	reply, err := s.StopWorkflowRun(context.Background(), &fleetgrpc.StopWorkflowRunRequest{Fleet: "alpha", RunId: r.ID})
	if err != nil || reply.GetStatus() != "stopped" {
		t.Fatalf("%v, %v", reply, err)
	}
}
