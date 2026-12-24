package server

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// A workflow's memory limit (fleet.Workflow.MemoryLimitGB) holds back the
// stages that need a new instance, a run's first stage too, while the
// instances of the workflow's own runs use more memory than it allows. They
// wait, in the order their runs started, and go once there is room.
//
// Memory is what the stats poller last measured of each instance. An instance
// that is still starting, or not measured yet, counts as no room: what it
// will use is not known, so waiting stages go one at a time rather than all
// at once into instances that measure nothing yet.
//
// Waiting only helps while a stage of the runs that hold the memory is in
// progress: only those finish and free it. When none is, such as a single
// instance run whose stage on a second deploy target waits on the run's own
// first instance, nothing would ever make room, and the earliest waiting run
// goes anyway.

// memoryWaitPrefix starts the Waiting of a visit held back by its workflow's
// memory limit. Such a visit has not started: its stage deadline does not run.
const memoryWaitPrefix = "waiting for memory"

// memoryStale is how old the last stats pass may be for the gate to use it.
const memoryStale = 4 * statsActivityInterval

// memoryWaiterTTL is how long a waiter is kept without its visit asking again:
// a run that ended or was cancelled stops asking.
const memoryWaiterTTL = 10 * time.Second

// heldForMemory says whether the visit waits on its workflow's memory limit.
func heldForMemory(v *workflowVisit) bool { return strings.HasPrefix(v.Waiting, memoryWaitPrefix) }

type workflowMemory struct {
	// mu is held from a gate's check through the instance create it admits,
	// so the instance is in the state before the next check.
	mu sync.Mutex
	// runs maps each run the daemon knows of to its workflowKey.
	runs map[string]string
	// busy are the runs with a stage in progress, as their last pass left them.
	busy map[string]bool
	// waiters are the visits each workflow holds back, by workflowKey then
	// waiterKey.
	waiters map[string]map[string]memoryWaiter
}

type memoryWaiter struct {
	order time.Time // the run's start: earlier runs go first
	seen  time.Time
}

func workflowKey(fleetName, workflow string) string { return fleetName + "\x00" + workflow }

func waiterKey(r *workflowRun, v *workflowVisit) string { return r.ID + "/" + v.Instance }

// noteWorkflowRun records which workflow a run belongs to, so the gate can
// count its instances.
func (s *service) noteWorkflowRun(r *workflowRun) {
	m := &s.workflowMemory
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runs == nil {
		m.runs, m.busy = map[string]string{}, map[string]bool{}
	}
	m.runs[r.ID] = workflowKey(r.Fleet, r.Workflow)
	m.busy[r.ID] = runInProgress(r)
}

// runInProgress says whether a stage of the running run is in progress: being
// created, recovered, run or published, not waiting. A start stage that waits
// for its run is: that run ends, and this one goes on.
func runInProgress(r *workflowRun) bool {
	if r.Status != "running" {
		return false
	}
	for _, v := range r.Visits {
		if v.Finished == nil && (v.Instance != "" || v.StartedRun != "") && v.Status != "pending" {
			return true
		}
	}
	return false
}

// memoryLimit is the workflow's limit in MB as it is now saved, or as the run
// froze it when the workflow is gone. 0: none.
func memoryLimit(st *state.State, r *workflowRun) float64 {
	gb := r.Definition.MemoryLimitGB
	if f := st.Fleets[r.Fleet]; f != nil {
		if w, ok := fleet.FindWorkflow(f.Settings.Workflows, r.Workflow); ok {
			gb = w.MemoryLimitGB
		}
	}
	return gb * 1024
}

// memoryGateLocked says why visit v of run r may not create its instance yet,
// or "" when it may. Called with s.workflowMemory.mu held.
func (s *service) memoryGateLocked(st *state.State, r *workflowRun, v *workflowVisit, limitMB float64, now time.Time) string {
	m := &s.workflowMemory
	key, me := workflowKey(r.Fleet, r.Workflow), waiterKey(r, v)
	if m.runs == nil {
		m.runs, m.busy = map[string]string{}, map[string]bool{}
	}
	m.runs[r.ID] = key
	if m.waiters == nil {
		m.waiters = map[string]map[string]memoryWaiter{}
	}
	waiting := m.waiters[key]
	if waiting == nil {
		waiting = map[string]memoryWaiter{}
		m.waiters[key] = waiting
	}
	waiting[me] = memoryWaiter{order: r.Started, seen: now}
	for k, w := range waiting {
		if now.Sub(w.seen) > memoryWaiterTTL {
			delete(waiting, k)
		}
	}
	// Keep the stats poller measuring while something waits on it.
	s.hub.wantStats(now.Add(memoryWaiterTTL))

	used, why, progressing := s.workflowMemoryUsed(st, r.Fleet, key, now)
	if why == "" && used > limitMB {
		why = fmt.Sprintf("this workflow's runs use %s of its %s limit", formatMB(used), formatMB(limitMB))
	}
	if why != "" && progressing {
		return memoryWaitPrefix + ": " + why
	}
	for k, w := range waiting {
		if k != me && (w.order.Before(r.Started) || w.order.Equal(r.Started) && k < me) {
			return memoryWaitPrefix + ": an earlier run of this workflow goes first"
		}
	}
	delete(waiting, me)
	// It creates an instance now: in progress before its next pass says so.
	m.busy[r.ID] = true
	return ""
}

// dropMemoryWaiter forgets a visit that no longer waits on a limit.
func (s *service) dropMemoryWaiter(r *workflowRun, v *workflowVisit) {
	m := &s.workflowMemory
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.waiters[workflowKey(r.Fleet, r.Workflow)], waiterKey(r, v))
}

// workflowMemoryUsed is the memory, in MB, the instances of the workflow's
// runs use, or why it is not known yet; and whether a stage of a run that
// holds one is in progress.
func (s *service) workflowMemoryUsed(st *state.State, fleetName, key string, now time.Time) (used float64, why string, progressing bool) {
	m := &s.workflowMemory
	f := st.Fleets[fleetName]
	if f == nil {
		return 0, "", false
	}
	var running []string
	for _, inst := range f.Instances {
		if inst.WorkflowRun == "" || m.runs[inst.WorkflowRun] != key {
			continue
		}
		switch inst.Status {
		case fleet.StatusCreating, fleet.StatusCloning:
			if why == "" {
				why = inst.Name + " is still starting"
			}
		case fleet.StatusRunning:
			running = append(running, inst.Name)
		default:
			continue
		}
		progressing = progressing || m.busy[inst.WorkflowRun]
	}
	if why != "" || len(running) == 0 {
		return 0, why, progressing
	}
	mem, passed := s.hub.instanceMemory(fleetName, running)
	if now.Sub(passed) > memoryStale {
		return 0, "measuring the memory of " + running[0], progressing
	}
	for _, name := range running {
		mb, ok := mem[name]
		if !ok {
			return 0, "measuring the memory of " + name, progressing
		}
		used += mb
	}
	return used, "", progressing
}

func formatMB(mb float64) string {
	if mb < 1024 {
		return fmt.Sprintf("%.0f MB", mb)
	}
	return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.2f", mb/1024), "0"), ".0") + " GB"
}

// wantStats keeps the stats poller measuring until the given time, though no
// client watches the runtime.
func (h *hub) wantStats(until time.Time) {
	for {
		old := h.statsWantedUntil.Load()
		if until.UnixNano() <= old || h.statsWantedUntil.CompareAndSwap(old, until.UnixNano()) {
			return
		}
	}
}

// instanceMemory is the measured memory, in MB, of the fleet's instances that
// have a measure, and when the stats pass that measured them started.
func (h *hub) instanceMemory(fleetName string, names []string) (map[string]float64, time.Time) {
	type answer struct {
		mem    map[string]float64
		passed time.Time
	}
	ch := make(chan answer, 1)
	if !h.post(func(h *hub) {
		out := map[string]float64{}
		for _, name := range names {
			if rt := h.runtime[fleetName+"/"+name]; rt.GetStats() != nil {
				out[name] = rt.GetStats().GetMemoryMb()
			}
		}
		ch <- answer{out, h.activityPassAt}
	}) {
		return nil, time.Time{}
	}
	a := <-ch
	return a.mem, a.passed
}
