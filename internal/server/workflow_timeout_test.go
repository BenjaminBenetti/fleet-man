package server

import (
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// A stage may take its workflow's stage timeout as saved now, else what the
// run froze, else the daemon's default.
func TestStageTimeoutLookup(t *testing.T) {
	r := sharedRun(t, true)
	if got := stageTimeout(&state.State{}, r); got != workflowStageTimeout || got != fleet.DefaultWorkflowStageTimeout {
		t.Fatalf("no timeout set: %v, want the 12h default", got)
	}
	r.Definition.StageTimeoutMinutes = 90
	if got := stageTimeout(&state.State{}, r); got != 90*time.Minute {
		t.Fatalf("the workflow is gone: %v, want what the run froze", got)
	}
	saved := r.Definition
	saved.StageTimeoutMinutes = 180
	st := &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha", Settings: fleet.FleetSettings{Workflows: []fleet.Workflow{saved}}}}}
	if got := stageTimeout(st, r); got != 3*time.Hour {
		t.Fatalf("raised after the run started: %v, want 3h", got)
	}
	saved.StageTimeoutMinutes = 0
	st.Fleets["alpha"].Settings.Workflows = []fleet.Workflow{saved}
	if got := stageTimeout(st, r); got != workflowStageTimeout {
		t.Fatalf("set back to the default: %v", got)
	}
}

// A stage past its timeout fails, saying how long it had; one within it goes on.
func TestStageTimeoutEndsAStage(t *testing.T) {
	isolateFleetDir(t)
	svc := newService()
	r := sharedRun(t, true)
	v := r.Visits[0]
	v.Started = time.Now().Add(-2 * time.Hour)
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		err     string
	}{
		{"past a workflow's timeout", 90 * time.Minute, "stage deadline exceeded after 1h30m (the workflow's stage timeout)"},
		{"within the default", 0, "is gone"},
		{"within a workflow's timeout", 3 * time.Hour, "is gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A gone instance a stage already ran in is the next thing checked,
			// with no side effects.
			observation := workflowObservation{visit: *v}
			err := svc.advanceVisit(r, &observation, nil, visitShare{launched: true, timeout: tc.timeout})
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err %v, want %q", err, tc.err)
			}
		})
	}
}
