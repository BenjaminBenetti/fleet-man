package server

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// A review whose verdict asks for a person notifies, quoting the review; a
// stage after the notify stage reads what it said.
const notifyWorkflowYAML = `
name: triage
entry_stage: review
stages:
  review:
    agent: worker
    inputs: {event: run.trigger_payload}
  tell:
    notify:
      message: "PR {{event.number}} needs you: {{review.summary}} ({{review.files.0}}{{review.missing}})"
    inputs: {review: stages.review.output, event: run.trigger_payload}
  after:
    agent: worker
    inputs: {said: stages.tell.output}
decisions:
  verdict:
    from: review
    field: verdict
    cases:
      human: {to: tell}
      fine: {finish: succeeded}
`

func notifyRun(t *testing.T, yaml string) *workflowRun {
	t.Helper()
	w, err := fleet.ParseWorkflow([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Validate([]fleet.Agent{sharedWorker}); err != nil {
		t.Fatal(err)
	}
	isolateFleetDir(t)
	if err := os.MkdirAll(workflowDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(&state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Agents: []fleet.Agent{sharedWorker}, Workflows: []fleet.Workflow{w}}}}}); err != nil {
		t.Fatal(err)
	}
	r := &workflowRun{ID: "0a1b2c3d4e5f60718293a4b5", Fleet: "alpha", Workflow: w.Name, Status: "running", Started: time.Now().UTC(), Round: 1, Payload: json.RawMessage(`{"number":7}`), Definition: w, Agents: map[string]fleet.Agent{"worker": sharedWorker}, Current: map[string]int{}, Returns: map[string]int32{}, SharedInstance: true}
	r.ready("", nil)
	return r
}

// drainHub runs what was posted to the hub, as its loop would.
func drainHub(h *hub) {
	for {
		select {
		case fn := <-h.in:
			fn(h)
		default:
			return
		}
	}
}

func TestWorkflowNotifyStageTellsAndPassesItOn(t *testing.T) {
	r := notifyRun(t, notifyWorkflowYAML)
	svc := newService()
	r.published(current(t, r, "review"), []byte(`{"verdict":"human","summary":"a flaky test","files":["a.go"]}`))
	tell := current(t, r, "tell")
	if tell.Instance != "" || tell.Session != "" || tell.Status != "pending" {
		t.Fatalf("a notify stage runs nowhere: %+v", tell)
	}
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	const said = "PR 7 needs you: a flaky test (a.go)"
	if tell.Status != "succeeded" || !tell.Released || tell.Finished == nil || string(tell.Output) != `{"message":"`+said+`"}` {
		t.Fatalf("tell %+v output %s", tell, tell.Output)
	}
	if len(r.Notifications) != 1 || r.Notifications[0].Message != said || r.Notifications[0].Stage != "tell" || r.Notifications[0].Round != 1 {
		t.Fatalf("notifications %+v", r.Notifications)
	}
	after := current(t, r, "after")
	if string(after.Inputs["said"]) != string(tell.Output) || after.Instance != "wf-"+r.ID || after.Session != "after-1" {
		t.Fatalf("the stage after it: %+v", after)
	}
	// Kept in the journal, counted in the list, and pushed.
	kept, err := readWorkflowRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept.Notifications) != 1 || kept.summary().GetNotifications() != 1 {
		t.Fatalf("journal %+v", kept.Notifications)
	}
	drainHub(svc.hub)
	got := svc.hub.workflowNotes.GetNotifications()
	if len(got) != 1 || got[0].GetId() != r.ID+"/tell/1" || got[0].GetMessage() != said || got[0].GetWorkflow() != "triage" || got[0].GetFleet() != "alpha" || got[0].GetRunId() != r.ID || got[0].GetStage() != "tell" {
		t.Fatalf("pushed %v", got)
	}
	// Done once: another pass says nothing more.
	if _, err := svc.agentlessStages(r); err != nil || len(r.Notifications) != 1 {
		t.Fatalf("again: %v %+v", err, r.Notifications)
	}
}

// The case that does not lead to it notifies nobody.
func TestWorkflowNotifyStageOnlyOnItsCase(t *testing.T) {
	r := notifyRun(t, notifyWorkflowYAML)
	svc := newService()
	r.published(current(t, r, "review"), []byte(`{"verdict":"fine"}`))
	if _, err := svc.agentlessStages(r); err != nil {
		t.Fatal(err)
	}
	if r.Status != "succeeded" || len(r.Notifications) != 0 || r.summary().GetNotifications() != 0 {
		t.Fatalf("run %s, notifications %+v", r.Status, r.Notifications)
	}
}

// A workflow that only notifies runs without an instance, and its
// notification reaches a client that watches.
func TestWorkflowOfANotifyStageAloneOverWatch(t *testing.T) {
	notifyRun(t, `
name: ping
entry_stage: tell
stages:
  tell:
    notify: {}
    inputs: {event: run.trigger_payload}
`)
	svc, client, cleanup := newTestServer(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := client.Watch(ctx, &fleetgrpc.WatchRequest{IncludeInitialState: true})
	if err != nil {
		t.Fatal(err)
	}
	// The snapshot has none yet.
	for {
		ev, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if n := ev.GetWorkflowNotifications(); n != nil {
			if len(n.GetNotifications()) != 0 {
				t.Fatalf("snapshot %v", n)
			}
			break
		}
	}
	id, err := svc.startWorkflow("alpha", "ping", "", "", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for {
		ev, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		n := ev.GetWorkflowNotifications().GetNotifications()
		if len(n) == 0 {
			continue
		}
		if len(n) != 1 || n[0].GetId() != id+"/tell/1" || n[0].GetMessage() != "ping reached tell" {
			t.Fatalf("pushed %v", n)
		}
		break
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r, err := readWorkflowRun(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status == "succeeded" {
			if len(r.Visits) != 1 || r.Visits[0].Instance != "" {
				t.Fatalf("visits %+v", r.Visits)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s: %s", r.Status, r.Failure)
		}
	}
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(st.Fleets["alpha"].Instances); n != 0 {
		t.Fatalf("%d instances", n)
	}
}

// A daemon that starts tells of the latest notifications in the journals,
// newest first.
func TestWorkflowNotesComeBackFromTheJournals(t *testing.T) {
	r := notifyRun(t, notifyWorkflowYAML)
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	finished := base.Add(time.Hour)
	r.Status, r.Finished = "succeeded", &finished
	r.Visits = nil
	r.Notifications = []workflowNotification{{Stage: "tell", Round: 1, Message: "first", At: base}, {Stage: "tell", Round: 2, Message: "third", At: base.Add(2 * time.Second)}}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	other := *r
	other.ID = "ffeeddccbbaa998877665544"
	// Lexically .1 sorts after .123, but it is earlier.
	other.Notifications = []workflowNotification{{Stage: "tell", Round: 1, Message: "second", At: base.Add(time.Second + 100*time.Millisecond)}, {Stage: "tell", Round: 2, Message: "fourth", At: base.Add(2*time.Second + 123*time.Millisecond)}}
	if err := other.save(); err != nil {
		t.Fatal(err)
	}
	svc := newService()
	svc.restoreWorkflows()
	var said []string
	for _, n := range svc.workflowNotes.list {
		said = append(said, n.GetMessage())
	}
	if !reflect.DeepEqual(said, []string{"fourth", "third", "second", "first"}) {
		t.Fatalf("restored %v", said)
	}
	drainHub(svc.hub)
	if n := svc.hub.workflowNotes.GetNotifications(); len(n) != 4 || n[0].GetId() != other.ID+"/tell/2" {
		t.Fatalf("pushed %v", n)
	}
	svc.workflowMu.Lock()
	tracked := len(svc.workflowWorkers)
	svc.workflowMu.Unlock()
	if tracked != 0 {
		t.Fatalf("finished runs are tracked: %d", tracked)
	}
}

// Watch carries the latest maxWorkflowNotes, once each.
func TestWorkflowNotesKeepTheLatest(t *testing.T) {
	var list []*fleetgrpc.WorkflowNotification
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	for i := range maxWorkflowNotes + 10 {
		list = append(list, &fleetgrpc.WorkflowNotification{Id: time.Duration(i).String(), At: base.Add(time.Duration(i) * time.Second).Format(noteTime)})
	}
	list = append(list, list[len(list)-1])
	got := newestNotes(list)
	if len(got) != maxWorkflowNotes || got[0].GetId() != time.Duration(maxWorkflowNotes+9).String() || got[1].GetId() != time.Duration(maxWorkflowNotes+8).String() {
		t.Fatalf("kept %d, newest %v %v", len(got), got[0], got[1])
	}
}
