package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// workflowStarter is the visit of a start stage that started a run.
type workflowStarter struct {
	RunID    string `json:"run_id"`
	Workflow string `json:"workflow"`
	Stage    string `json:"stage"`
	Round    int    `json:"round"`
}

// startedRunID is the ID of the run a start stage starts in a round. It is
// always the same, so a daemon that stopped before the starting run's journal
// had it finds that run again.
func startedRunID(parent, stage string, round int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d", parent, stage, round))
	return hex.EncodeToString(sum[:12])
}

// agentlessStages does the run's pending notify and start stages, each as soon
// as it is ready. Their results are published at once, so the stages after them
// may start.
//
// A start stage that waits stays running until the run it started has ended, or
// until the run's stage timeout.
//
// A start that may work later leaves its stage pending, waiting on the reason,
// and is returned as retry: the actor's next pass tries it again. What the
// other stages did is kept. After err the journal and r may differ.
func (s *service) agentlessStages(r *workflowRun) (retry, err error) {
	var said []workflowNotification
	changed := false
	// Such a stage may make another one ready: the loop takes it too.
	for i := 0; i < len(r.Visits) && r.Status == "running"; i++ {
		v := r.Visits[i]
		st, ok := r.Definition.Stages[v.Stage]
		if v.Finished != nil || !ok || !st.Agentless() {
			continue
		}
		var result any
		if st.Notify != nil {
			n := workflowNotification{Stage: v.Stage, Round: v.Round, Message: st.Notify.Text(r.Workflow, v.Stage, v.Inputs), At: time.Now().UTC()}
			r.Notifications = append(r.Notifications, n)
			said = append(said, n)
			result = map[string]string{"message": n.Message}
		} else {
			id, err := v.StartedRun, error(nil)
			if id == "" {
				id, err = s.startFromStage(r, v, st.Start.Workflow)
			}
			switch status.Code(err) {
			case codes.OK:
			case codes.InvalidArgument, codes.NotFound:
				// Trying again would not help.
				v.Released, v.Waiting = true, ""
				r.fail(v, fmt.Errorf("start workflow %q: %s", st.Start.Workflow, status.Convert(err).Message()))
				changed = true
				continue
			default:
				retry = errors.Join(retry, fmt.Errorf("stage %s: start workflow %q: %w", v.Stage, st.Start.Workflow, err))
				if why := fmt.Sprintf("cannot start workflow %q yet: %v", st.Start.Workflow, err); v.Waiting != why {
					v.Waiting = why
					changed = true
				}
				continue
			}
			if !st.Start.Wait {
				result = map[string]string{"workflow": st.Start.Workflow, "run_id": id}
			} else {
				if v.StartedRun == "" {
					v.StartedRun, v.Status, v.Waiting = id, "running", ""
					changed = true
				}
				ended, err := endedRun(r, v)
				if err != nil {
					r.fail(v, err)
					changed = true
					continue
				}
				if ended == nil {
					continue
				}
				result = ended
			}
		}
		out, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		v.Released, v.Waiting = true, ""
		r.published(v, out)
		changed = true
	}
	if changed {
		// Kept before it is told, so a daemon that stops in between tells it
		// from the journal when it starts.
		if err := r.save(); err != nil {
			return nil, err
		}
		if len(said) > 0 {
			s.addWorkflowNotes(r.notes(said))
		}
	}
	return retry, nil
}

// awaitedRun is the result of a start stage that waited: which run it started,
// how that run ended and what it ended with.
type awaitedRun struct {
	Workflow string `json:"workflow"`
	RunID    string `json:"run_id"`
	// Status is the run's: succeeded, needs_attention, failed or stopped.
	Status string `json:"status"`
	// Result is what the run ended with, if anything: what its workflow
	// returns, else the result of the stage that ended it.
	Result  json.RawMessage `json:"result,omitempty"`
	Failure string          `json:"failure,omitempty"`
}

// endedRun is the result of the visit v of a start stage that waits, or nil
// while the run it started goes on. An error ends the wait: the stage took too
// long, or that run is gone.
func endedRun(r *workflowRun, v *workflowVisit) (*awaitedRun, error) {
	child, err := readWorkflowRun(v.StartedRun)
	switch {
	case status.Code(err) == codes.NotFound:
		return nil, fmt.Errorf("the run it waits for, %s, is gone", v.StartedRun)
	case err != nil:
		// It may be read later; the timeout below bounds that.
		flog.Warn("awaited workflow run unreadable", "run", r.ID, "stage", v.Stage, "awaited", v.StartedRun, "err", err)
	case child.Status != "running":
		return &awaitedRun{Workflow: child.Workflow, RunID: child.ID, Status: child.Status, Result: child.Result, Failure: child.Failure}, nil
	}
	st, err := state.Load()
	if err != nil {
		// The next pass looks again.
		return nil, nil
	}
	if timeout := stageTimeout(st, r); time.Since(v.Started) >= timeout {
		return nil, fmt.Errorf("the run it waits for, %s, did not end within %s (the workflow's stage timeout)", v.StartedRun, fleet.FormatTimeout(timeout))
	}
	return nil, nil
}

// awaits says whether v is the visit of a start stage that waits.
func (r *workflowRun) awaits(v *workflowVisit) bool {
	start := r.Definition.Stages[v.Stage].Start
	return start != nil && start.Wait
}

// stopAwaitedRuns stops the runs that r no longer waits for: r was stopped or
// ended otherwise, went back, or waited too long. It says whether one of them
// has yet to stop; the visit is released once it has. One that cannot be asked
// now is asked again in the next pass, and holds up nothing else of r.
func (s *service) stopAwaitedRuns(r *workflowRun) (stopping bool, err error) {
	changed := false
	later := func(id string, err error) {
		flog.Warn("cannot stop an awaited workflow run yet", "run", r.ID, "awaited", id, "err", err)
		stopping = true
	}
	for _, v := range r.Visits {
		if v.Finished == nil || v.Released || !r.awaits(v) {
			continue
		}
		// Not StartedRun: a daemon that stopped right after it started the run
		// did not note it.
		id := startedRunID(r.ID, v.Stage, v.Round)
		child, err := readWorkflowRun(id)
		if err != nil && status.Code(err) != codes.NotFound {
			later(id, err)
			continue
		}
		if err == nil && child.Status == "running" {
			if err := atomicfile.Write(workflowStopPath(id), []byte("stop\n"), 0600); err != nil {
				later(id, err)
				continue
			}
			s.trackWorkflow(id)
			stopping = true
			continue
		}
		// Left when that run ended on its own first.
		_ = os.Remove(workflowStopPath(id))
		v.Released, changed = true, true
	}
	if changed {
		err = r.save()
	}
	return stopping, err
}

// startFromStage starts the workflow a start stage's visit names, once, and
// returns the new run's ID. The new run's payload is the visit's inputs.
func (s *service) startFromStage(r *workflowRun, v *workflowVisit, workflow string) (string, error) {
	id := startedRunID(r.ID, v.Stage, v.Round)
	// Started before, but this run's journal does not have it: the daemon
	// stopped in between, or could not save it. It counts whatever became of
	// its workflow since.
	_, err := readWorkflowRun(id)
	if err == nil {
		s.trackWorkflow(id)
		return id, nil
	}
	if status.Code(err) != codes.NotFound {
		return "", err
	}
	if r.Depth >= fleet.MaxWorkflowChain {
		return "", status.Errorf(codes.InvalidArgument, "at most %d runs may start each other in a row, and this run is number %d", fleet.MaxWorkflowChain, r.Depth)
	}
	input, err := json.Marshal(v.Inputs)
	if err != nil {
		return "", err
	}
	return id, s.startWorkflowRun(&workflowRun{
		ID: id, Fleet: r.Fleet, Workflow: workflow, Payload: input, Depth: r.Depth + 1,
		StartedBy: &workflowStarter{RunID: r.ID, Workflow: r.Workflow, Stage: v.Stage, Round: v.Round},
	})
}
