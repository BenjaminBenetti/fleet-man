package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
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
// A start that may work later leaves its stage pending. What the other stages
// did is kept, and the error returned: the actor's next pass tries it again.
func (s *service) agentlessStages(r *workflowRun) error {
	var said []workflowNotification
	var retry error
	done := false
	// Such a stage may make another one ready: the loop takes it too.
	for i := 0; i < len(r.Visits) && r.Status == "running"; i++ {
		v := r.Visits[i]
		st, ok := r.Definition.Stages[v.Stage]
		if v.Finished != nil || !ok || !st.Agentless() {
			continue
		}
		var result map[string]string
		if st.Notify != nil {
			n := workflowNotification{Stage: v.Stage, Round: v.Round, Message: st.Notify.Text(r.Workflow, v.Stage, v.Inputs), At: time.Now().UTC()}
			r.Notifications = append(r.Notifications, n)
			said = append(said, n)
			result = map[string]string{"message": n.Message}
		} else {
			id, err := s.startFromStage(r, v, st.Start.Workflow)
			switch status.Code(err) {
			case codes.OK:
			case codes.InvalidArgument, codes.NotFound:
				// Trying again would not help.
				v.Released = true
				r.fail(v, fmt.Errorf("start workflow %q: %s", st.Start.Workflow, status.Convert(err).Message()))
				done = true
				continue
			default:
				retry = errors.Join(retry, fmt.Errorf("stage %s: start workflow %q: %w", v.Stage, st.Start.Workflow, err))
				continue
			}
			result = map[string]string{"workflow": st.Start.Workflow, "run_id": id}
		}
		out, err := json.Marshal(result)
		if err != nil {
			return err
		}
		v.Released = true
		r.published(v, out)
		done = true
	}
	if done {
		// Kept before it is told, so a daemon that stops in between tells it
		// from the journal when it starts.
		if err := r.save(); err != nil {
			return err
		}
		if len(said) > 0 {
			s.addWorkflowNotes(r.notes(said))
		}
	}
	return retry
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
