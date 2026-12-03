package server

import (
	"context"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/mounts/projectsync"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// One daemon loop owns all steady-state reconciliation. No terminal or Watch
// subscription is required. A stopped daemon or checkout catches up on resume.
func pollProjectSettings(ctx context.Context) {
	type target struct {
		f *fleet.Fleet
		i *fleet.Instance
	}
	for ctx.Err() == nil {
		st, err := state.Load()
		if err == nil {
			var targets []target
			for _, f := range st.Fleets {
				if !f.Settings.ClaudeCodeMount {
					continue
				}
				for _, i := range f.Instances {
					if i.Status == fleet.StatusRunning && i.ContainerID != "" && backendutil.CapabilitiesFor(i).SupportsSharedMounts() {
						targets = append(targets, target{f: f, i: i})
					}
				}
			}
			forEachBounded(len(targets), 2, func(n int) {
				t := &targets[n]
				if ctx.Err() != nil {
					return
				}
				err := projectsync.Sync(ctx, t.f, backendutil.NewForInstance(t.i, false), t.i.WorkspaceDir)
				if ctx.Err() != nil {
					return
				}
				const prefix = "Project settings sync: "
				line := ""
				if err != nil {
					line = prefix + err.Error() + ". Back up local edits before removing this checkout."
				}
				state.ReplaceWarnLine(t.f.Name, t.i.Name, prefix, line)
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
