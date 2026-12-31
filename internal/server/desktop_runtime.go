package server

import (
	"context"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// A successful capture always includes a final list, even if it is empty.
// Preserve the previous list during a transport failure or a broken probe.
func capturedDesktops(c backend.AllSessions) ([]*fleetgrpc.DesktopSession, bool) {
	if !c.OK {
		return nil, false
	}
	raw, found := c.ExtraFiles[backend.DesktopListKey]
	if !found {
		return nil, false
	}
	if raw == "[]" {
		return nil, true
	}
	ds, err := parseDesktopSessionsJSON(raw)
	return ds, err == nil
}

// refreshDesktops publishes a mutation without waiting for the next activity
// pass. The running supervisors remain the source of truth on reconnect or
// if this best-effort read fails.
func (s *service) refreshDesktops(fleetName string, inst *fleet.Instance) {
	if s.hub == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.bgCtx, 10*time.Second)
	defer cancel()
	start := time.Now()
	ds, err := listDesktops(ctx, inst)
	if err != nil {
		return
	}
	s.hub.post(func(h *hub) {
		if start.Before(h.activityPassAt) {
			return
		}
		h.applyRuntime([]runtimeUpdate{{fleetName, inst.Name, func(r *fleetgrpc.InstanceRuntime) {
			if h.mergeDesktops(r, inst.ContainerID, start, ds) {
				h.desktopRefreshed[runtimeKey(fleetName, inst.Name)] = start
			}
		}}})
	})
}

// mergeDesktops rejects results from an earlier pass, a previous incarnation
// of a container, or a stopped instance. Runs on the hub loop.
func (h *hub) mergeDesktops(r *fleetgrpc.InstanceRuntime, containerID string, start time.Time, ds []*fleetgrpc.DesktopSession) bool {
	key := runtimeKey(r.Fleet, r.Instance)
	if start.Before(h.desktopRefreshed[key]) {
		return false
	}
	inst, _ := h.st.GetFleets()[r.Fleet].FindInstance(r.Instance)
	if inst.GetStatus() != fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING || inst.GetContainerId() != containerID {
		return false
	}
	delete(h.desktopRefreshed, key)
	r.Desktops = ds
	return true
}

// A stopped or replaced instance drops out of the periodic capture. Remove
// its desktops here so neither Watch nor GetState replays them on restart.
func (h *hub) clearEndedDesktops(previous *fleetgrpc.State) {
	var ups []runtimeUpdate
	for key, rt := range h.runtime {
		if len(rt.Desktops) == 0 && h.desktopRefreshed[key].IsZero() {
			continue
		}
		old, _ := previous.GetFleets()[rt.Fleet].FindInstance(rt.Instance)
		now, _ := h.st.GetFleets()[rt.Fleet].FindInstance(rt.Instance)
		if now.GetStatus() == fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING && old.GetContainerId() == now.GetContainerId() {
			continue
		}
		if now == nil {
			delete(h.desktopRefreshed, key)
		} else if old.GetStatus() == fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING {
			// A stop/start may keep the same container ID. Hold the cutoff
			// until the first successful probe after the restart.
			h.desktopRefreshed[key] = time.Now()
		}
		if len(rt.Desktops) == 0 {
			continue
		}
		ups = append(ups, runtimeUpdate{rt.Fleet, rt.Instance, func(r *fleetgrpc.InstanceRuntime) {
			r.Desktops = nil
		}})
	}
	h.applyRuntime(ups)
}
