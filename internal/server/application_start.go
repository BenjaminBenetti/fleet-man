package server

import (
	"context"
	"os"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Space out background execs, including the ones restored after a restart.
// Interactive viewers always join immediately.
const applicationStartInterval = 300 * time.Millisecond

type collectionChange struct {
	inst *fleet.Instance
	mode collectionMode
}

// Remember the runs whose panel was opened. A fleet default must never
// create that marker, or it would keep collecting when switched back off.
func (h *applicationHub) resume(ctx context.Context) {
	h.bgCtx, h.cancel = context.WithCancel(ctx)
	h.pending = make(map[applicationKey]*collectionChange)
	st, err := state.Load()
	if err != nil {
		return
	}
	for name, f := range st.Fleets {
		for _, inst := range f.Instances {
			key := applicationKey{name, inst.Name}
			p, _ := preference(key, inst)
			if p == nil || p.Off {
				continue
			}
			if p.Container != inst.ContainerID || inst.Status != fleet.StatusRunning {
				_ = os.Remove(key.preferencePath())
				continue
			}
			h.pending[key] = &collectionChange{inst, collectionOn}
		}
	}
	h.onState(st)
}

// Coalesce state changes while a large fleet is starting. Drop pending
// starts for stopped or replaced instances and withdrawn fleet defaults.
func (h *applicationHub) queueCollectionLocked(st *state.State, running map[applicationKey]*fleet.Instance) {
	if h.bgCtx == nil || h.bgCtx.Err() != nil {
		return
	}
	for key, change := range h.pending {
		if !sameApplicationRun(change.inst, running[key]) {
			delete(h.pending, key)
			if change.mode == collectionOn {
				h.retireLocked(key, change.inst)
			}
		}
	}
	for key, inst := range running {
		auto := st.Fleets[key.fleet].Settings.AutoStartTelemetry
		w, change := h.watches[key], h.pending[key]
		switch {
		case change != nil && change.mode == collectionOn:
			continue // restoring a panel's choice is independent of the fleet
		case auto && (w == nil || w.mode == collectionUnopened):
			if change == nil || change.mode != collectionAuto {
				h.pending[key] = &collectionChange{inst, collectionAuto}
			}
		case !auto && w != nil && w.mode == collectionAuto:
			h.pending[key] = &collectionChange{inst, collectionUnopened}
		default:
			delete(h.pending, key)
		}
	}
	if len(h.pending) > 0 && !h.draining {
		h.draining = true
		h.wg.Go(h.drainCollection)
	}
}

func (h *applicationHub) drainCollection() {
	for {
		h.mu.Lock()
		if h.closed || h.bgCtx.Err() != nil || len(h.pending) == 0 {
			h.draining = false
			h.mu.Unlock()
			return
		}
		var key applicationKey
		var change *collectionChange
		for key, change = range h.pending {
			if change.mode == collectionUnopened {
				break // pause before starting any more
			}
		}
		h.mu.Unlock()
		if h.applyCollection(key, change) {
			select {
			case <-h.bgCtx.Done():
				return
			case <-time.After(applicationStartInterval):
			}
		}
	}
}

// Recheck the preference and the queue entry after waiting. A new panel,
// a user opt-out, removal or a newer state can all supersede this request.
func (h *applicationHub) applyCollection(key applicationKey, c *collectionChange) bool {
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	p, err := preference(key, c.inst)
	if c.mode.collecting() && err == nil && (p == nil || !p.Off) {
		h.resumeHistory(key, c.inst)
	}
	h.mu.Lock()
	if h.closed || h.bgCtx.Err() != nil || h.pending[key] != c {
		h.mu.Unlock()
		return false
	}
	delete(h.pending, key)
	w := h.watches[key]
	if c.mode == collectionUnopened && w != nil && w.mode == collectionAuto {
		w.pauseLocked(collectionUnopened)
		return false
	}
	defer h.mu.Unlock()
	if !c.mode.collecting() || err != nil || p != nil && p.Off || w != nil && w.mode.collecting() {
		return false
	}
	if c.mode == collectionOn && (p == nil || p.Container != c.inst.ContainerID) {
		return false
	}
	h.ensureLocked(h.bgCtx, key, c.inst, c.mode)
	return true
}
