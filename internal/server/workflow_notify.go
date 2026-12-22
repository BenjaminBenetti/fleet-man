package server

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

// workflowNotification is a durable notify-stage message or question episode.
type workflowNotification struct {
	Stage      string    `json:"stage"`
	Round      int       `json:"round"`
	Message    string    `json:"message"`
	At         time.Time `json:"at"`
	QuestionID string    `json:"question_id,omitempty"`
}

// noteTime is RFC 3339 of a fixed width, so that newer sorts after.
const noteTime = "2006-01-02T15:04:05.000000000Z07:00"

// maxWorkflowNotes is how many of the latest notifications Watch carries: a
// client tells its user of those new to it, and the runs keep them all.
const maxWorkflowNotes = 100

// workflowNotes are the latest notifications of every run, newest first.
type workflowNotes struct {
	mu   sync.Mutex
	list []*fleetgrpc.WorkflowNotification
}

// notes are a run's notifications as Watch carries them.
func (r *workflowRun) notes(list []workflowNotification) []*fleetgrpc.WorkflowNotification {
	out := make([]*fleetgrpc.WorkflowNotification, 0, len(list))
	for _, n := range list {
		id := fmt.Sprintf("%s/%s/%d", r.ID, n.Stage, n.Round)
		if n.QuestionID != "" {
			id += "/question/" + n.QuestionID
		}
		out = append(out, &fleetgrpc.WorkflowNotification{
			Id: id, Fleet: r.Fleet, Workflow: r.Workflow, RunId: r.ID, QuestionId: n.QuestionID,
			Stage: n.Stage, Round: int32(n.Round), Message: n.Message, At: n.At.UTC().Format(noteTime),
		})
	}
	return out
}

// setWorkflowNotes replaces the latest notifications with the newest of
// these, from the journals, and pushes them.
func (s *service) setWorkflowNotes(all []*fleetgrpc.WorkflowNotification) {
	s.workflowNotes.mu.Lock()
	s.workflowNotes.list = newestNotes(all)
	snapshot := s.workflowNotesLocked()
	s.workflowNotes.mu.Unlock()
	s.pushWorkflowNotes(snapshot)
}

// addWorkflowNotes adds new notifications and pushes the latest.
func (s *service) addWorkflowNotes(add []*fleetgrpc.WorkflowNotification) {
	s.workflowNotes.mu.Lock()
	s.workflowNotes.list = newestNotes(append(slices.Clone(add), s.workflowNotes.list...))
	snapshot := s.workflowNotesLocked()
	s.workflowNotes.mu.Unlock()
	s.pushWorkflowNotes(snapshot)
}

func (s *service) workflowNotesLocked() *fleetgrpc.WorkflowNotifications {
	out := &fleetgrpc.WorkflowNotifications{}
	for _, n := range s.workflowNotes.list {
		out.Notifications = append(out.Notifications, proto.Clone(n).(*fleetgrpc.WorkflowNotification))
	}
	return out
}

func (s *service) pushWorkflowNotes(snapshot *fleetgrpc.WorkflowNotifications) {
	if s.hub == nil {
		return
	}
	s.hub.post(func(h *hub) { h.broadcastWorkflowNotifications(snapshot) })
}

// newestNotes sorts notifications newest first, once each, and keeps the
// latest maxWorkflowNotes.
func newestNotes(list []*fleetgrpc.WorkflowNotification) []*fleetgrpc.WorkflowNotification {
	slices.SortStableFunc(list, func(a, b *fleetgrpc.WorkflowNotification) int {
		if c := strings.Compare(b.GetAt(), a.GetAt()); c != 0 {
			return c
		}
		return strings.Compare(a.GetId(), b.GetId())
	})
	list = slices.CompactFunc(list, func(a, b *fleetgrpc.WorkflowNotification) bool { return a.GetId() == b.GetId() })
	if len(list) > maxWorkflowNotes {
		list = list[:maxWorkflowNotes]
	}
	return list
}
