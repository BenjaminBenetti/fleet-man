package server

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

type workflowQuestion struct {
	ID   string `json:"id"`
	Pane string `json:"pane"`
}

// recordQuestions runs on the journal's single writer. A reported episode may
// already have an answer by the time the actor sees it. Its notification is
// still durable; only unanswered episodes appear in the visit's Questions.
func (r *workflowRun) recordQuestions(v *workflowVisit, reports []questions.Question, sources questions.Registry) ([]workflowQuestion, []workflowNotification) {
	// Keep a stored notification's public ID, including a pre-upgrade ID
	// that its source still recognizes. This preserves bell/read state and
	// lets the run detail match the note to the current terminal.
	known := make(map[string]string)
	for _, n := range r.Notifications {
		if n.Stage == v.Stage && n.Round == v.Round && n.QuestionID != "" {
			known[sources.CanonicalID(n.QuestionID)] = n.QuestionID
		}
	}
	var live []workflowQuestion
	var added []workflowNotification
	for _, q := range reports {
		id, ok := known[q.ID]
		if !ok {
			id = q.ID
			known[id] = id
			added = append(added, workflowNotification{
				Stage: v.Stage, Round: v.Round, At: time.Now().UTC(),
				Message: "Waiting for user input", QuestionID: id,
			})
		}
		if q.Active {
			live = append(live, workflowQuestion{ID: id, Pane: q.Pane})
		}
	}
	slices.SortFunc(live, func(a, b workflowQuestion) int { return strings.Compare(a.ID, b.ID) })
	r.Notifications = append(r.Notifications, added...)
	return live, added
}

// ResolveWorkflowQuestion checks the journal's current visit and rechecks the
// actual terminal. History remains accessible after a question has expired.
func (s *service) ResolveWorkflowQuestion(_ context.Context, req *fleetgrpc.ResolveWorkflowQuestionRequest) (*fleetgrpc.ResolveWorkflowQuestionReply, error) {
	empty := &fleetgrpc.ResolveWorkflowQuestionReply{}
	r, err := readWorkflowRun(req.GetRunId())
	if err != nil {
		return nil, err
	}
	i, ok := r.Current[req.GetStage()]
	if r.Fleet != req.GetFleet() || r.Status != "running" || !ok || i < 0 || i >= len(r.Visits) {
		return empty, nil
	}
	v := r.Visits[i]
	if v == nil || v.Stage != req.GetStage() || v.Finished != nil || v.Status != "running" || v.Round != int(req.GetRound()) || v.QuestionContainerID == "" {
		return empty, nil
	}
	sources := s.hub.questionSources
	id := sources.CanonicalID(req.GetQuestionId())
	if id == "" {
		return empty, nil
	}
	index := slices.IndexFunc(v.Questions, func(q workflowQuestion) bool { return sources.CanonicalID(q.ID) == id })
	if index < 0 {
		return empty, nil
	}
	st, err := state.Load()
	if err != nil {
		return nil, err
	}
	inst := findInstance(st, r.Fleet, v.Instance)
	if inst == nil || inst.WorkflowRun != r.ID || inst.Status != fleet.StatusRunning || inst.ContainerID != v.QuestionContainerID {
		return empty, nil
	}
	q := v.Questions[index]
	session := workflowVisitSession(v)
	check := "(\n" + sources.TargetScript(session, q.Pane, q.ID) + "\n) && printf live"
	out, err := s.hub.backendFor(inst).RunScript(inst.ContainerID, check)
	if err != nil || out != "live" {
		return empty, nil
	}
	return &fleetgrpc.ResolveWorkflowQuestionReply{Instance: inst.Name, ContainerId: inst.ContainerID, Session: session, Pane: q.Pane}, nil
}
