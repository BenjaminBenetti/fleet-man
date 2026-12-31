package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/server/telemetry"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Only this preference survives fleetd. Enabled is for this run, off is
// for this instance (including a stop/start or a changed container id).
// Absence means the application panel has not been opened yet.
type collectionPreference struct {
	Created   time.Time
	Container string
	Off       bool
}

func (key applicationKey) preferencePath() string {
	return filepath.Join(state.ApplicationDir(key.fleet, key.instance), "collection.json")
}

func preference(key applicationKey, inst *fleet.Instance) (*collectionPreference, error) {
	b, err := os.ReadFile(key.preferencePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var p collectionPreference
	if err != nil || json.Unmarshal(b, &p) != nil || p.Container == "" {
		return nil, status.Error(codes.Internal, "Could not read the telemetry setting.")
	}
	if !p.Created.Equal(inst.CreatedAt) {
		return nil, nil
	}
	return &p, nil
}

func savePreference(key applicationKey, inst *fleet.Instance, enabled bool) error {
	path := key.preferencePath()
	b, err := json.Marshal(collectionPreference{Created: inst.CreatedAt, Container: inst.ContainerID, Off: !enabled})
	if err != nil || os.MkdirAll(filepath.Dir(path), 0700) != nil || atomicfile.Write(path, b, 0600) != nil {
		return status.Error(codes.Internal, "Could not save the telemetry setting.")
	}
	return nil
}

func firstOpen(key applicationKey, inst *fleet.Instance) (bool, error) {
	p, err := preference(key, inst)
	if err != nil {
		return false, err
	}
	if p != nil && (p.Off || p.Container == inst.ContainerID) {
		return !p.Off, nil
	}
	return true, savePreference(key, inst, true)
}

// Resume before accepting clients. Never create a preference on startup,
// and never attach to another instance that happens to reuse the name.
func (h *applicationHub) resume(ctx context.Context) {
	st, err := state.Load()
	if err != nil {
		return
	}
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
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
			h.mu.Lock()
			if !h.closed && ctx.Err() == nil {
				h.ensureLocked(ctx, key, inst, true)
			}
			h.mu.Unlock()
		}
	}
}

// Called off the state-poller loop. Do not erase a subsequent open or a
// user choice made while this instance was stopping.
func (w *applicationWatch) retireCollection() {
	h := w.hub
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	h.mu.Lock()
	active := h.watches[w.key] != nil
	h.mu.Unlock()
	if active {
		return
	}
	if p, _ := preference(w.key, w.inst); p != nil && !p.Off && p.Container == w.inst.ContainerID {
		_ = os.Remove(w.key.preferencePath())
	}
}

func (s *service) SetApplicationTelemetry(_ context.Context, r *fleetgrpc.SetApplicationTelemetryRequest) (*fleetgrpc.SetApplicationTelemetryReply, error) {
	key := applicationKey{r.GetFleet(), r.GetInstance()}
	h := s.applications
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	inst, err := resolveServerInstance(key.fleet, key.instance)
	if err != nil {
		return nil, err
	}
	p, err := preference(key, inst)
	if err != nil {
		return nil, err
	}
	if p == nil || !p.Off && p.Container != inst.ContainerID {
		return nil, status.Error(codes.FailedPrecondition, "Open the application panel first.")
	}
	if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
		return nil, status.Error(codes.FailedPrecondition, "Start the instance first.")
	}
	if err := savePreference(key, inst, r.Enabled); err != nil {
		return nil, err
	}
	if p.Off && r.Enabled {
		h.mu.Lock()
		history := h.histories[key]
		h.mu.Unlock()
		if history.matches(inst) {
			history.store.Resume(time.Now())
		}
	}
	h.mu.Lock()
	if h.closed || s.bgCtx.Err() != nil {
		h.mu.Unlock()
		return nil, status.Error(codes.Unavailable, "The daemon is stopping.")
	}
	w := h.watches[key]
	if r.Enabled {
		w = h.ensureLocked(s.bgCtx, key, inst, true)
		w.cancelIdleLocked()
	}
	if w == nil || !w.matches(inst) || w.collecting == r.Enabled {
		h.mu.Unlock()
		return &fleetgrpc.SetApplicationTelemetryReply{}, nil
	}
	w.collecting = r.Enabled
	select {
	case w.changed <- struct{}{}:
	default:
	}
	w.publishLocked()
	w.idleLocked()
	h.mu.Unlock()
	if !r.Enabled {
		// Wait for a batch already being decoded without holding the hub
		// lock. Subsequent batches see collecting=false and are discarded.
		w.records.Lock()
		m := w.store.Pause()
		w.records.Unlock()
		h.mu.Lock()
		w.summary = m
		if h.watches[key] == w {
			w.publishLocked()
		}
		h.mu.Unlock()
	}
	return &fleetgrpc.SetApplicationTelemetryReply{}, nil
}

var queryTraceID = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)

func (s *service) QueryApplicationTelemetry(ctx context.Context, r *fleetgrpc.QueryApplicationTelemetryRequest) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
	key := applicationKey{r.GetFleet(), r.GetInstance()}
	inst, err := resolveServerInstance(key.fleet, key.instance)
	if err != nil {
		return nil, err
	}
	h := s.applications
	h.mu.Lock()
	history := h.histories[key]
	h.mu.Unlock()
	if id := r.TraceId; id != "" && (!queryTraceID.MatchString(id) || id == "00000000000000000000000000000000") {
		return nil, status.Error(codes.InvalidArgument, "Use a nonzero 32-digit hexadecimal trace id.")
	}
	var store *telemetry.Store
	if history.matches(inst) {
		store = history.store
	}
	reply, err := store.Query(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if store == nil {
		h.preferenceMu.Lock()
		p, err := preference(key, inst)
		h.preferenceMu.Unlock()
		if err != nil {
			return nil, err
		}
		sources := &fleetgrpc.AppSources{Telemetry: "none-seen", TelemetryDetail: "Open the application panel to start collection."}
		if p != nil && p.Off {
			sources.Telemetry, sources.TelemetryDetail = "off", ""
		} else if inst.Status != fleet.StatusRunning {
			sources.TelemetryDetail = "The instance is stopped."
		}
		return &fleetgrpc.QueryApplicationTelemetryReply{Sources: sources}, nil
	}
	// The watcher may have gone idle while the search was running.
	// Only a stop or replacement invalidates the history itself.
	h.mu.Lock()
	if h.histories[key] != history {
		h.mu.Unlock()
		return nil, status.Error(codes.Aborted, "Telemetry collection changed. Try again.")
	}
	sources := &fleetgrpc.AppSources{}
	if w := h.watches[key]; w != nil {
		// Omit unrelated workspace files and the discovery report.
		src := w.view.Sources
		sources = &fleetgrpc.AppSources{Engine: src.Engine, Helper: src.Helper, Detail: src.Detail,
			Telemetry: src.Telemetry, StandIn: src.StandIn, Sampled: src.Sampled, Missed: src.Missed, TelemetryDetail: src.TelemetryDetail,
			UnservedTarget: src.UnservedTarget, Waiting: src.Waiting, HasTraces: src.HasTraces}
	} else {
		history.summary.Off(sources)
	}
	h.mu.Unlock()
	history.store.UpdateSources(time.Now(), sources)
	reply.Sources = sources
	return reply, nil
}

func (s *applicationSource) collection() *telemetry.Store {
	w := s.w
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	// Node ids can be the same on a private engine and a shared one.
	// Only the current private source can contribute background records.
	if w.helper != s || w.ctx.Err() != nil || !w.collecting || s.view.Sources.GetEngine() != "own" {
		return nil
	}
	return w.store
}

func (s *applicationSource) console(batch *fleetgrpc.ApplicationLogsReply) {
	s.w.records.Lock()
	defer s.w.records.Unlock()
	store := s.collection()
	if store == nil {
		return
	}
	var lines []*fleetgrpc.AppLogLine
	for _, l := range batch.Lines {
		if s.view.Allows("logs", l.Node) {
			if line := appview.ConsoleLine(l); line != nil {
				lines = append(lines, line)
			}
		}
	}
	store.Console(lines, batch.Dropped != 0 || len(lines) != len(batch.Lines))
}

func (s *applicationSource) ingest(r *tap.Record) {
	s.w.records.Lock()
	defer s.w.records.Unlock()
	store := s.collection()
	if store == nil {
		return
	}
	now := time.Now()
	known := s.view.Nodes[r.Node] != nil
	if r.Missed || !known {
		store.Add(appview.Batch{Missed: true}, now)
	}
	if !known {
		return
	}
	if r.TLS {
		store.Encrypted(now)
		return
	}
	if len(r.Body) > 0 {
		b := appview.DecodeOTLP(r, s.routes, now)
		// A ratio sampler can be visible only in the exporter settings.
		// Preserve that qualification when its traces outlive discovery.
		if len(b.Spans) != 0 && s.view.Sources.GetSampled() {
			b.Sampled = true
		}
		for i, span := range b.Spans {
			if span.Caller != "" && s.view.Nodes[span.Caller] == nil {
				b.Spans[i].Caller = "" // the route and map can change in separate frames
			}
		}
		store.Add(b, now)
	}
}

func (w *applicationWatch) missedTelemetry() {
	w.records.Lock()
	defer w.records.Unlock()
	w.hub.mu.Lock()
	collecting := w.collecting && w.main.Sources.GetEngine() == "own"
	w.hub.mu.Unlock()
	if collecting {
		w.store.Add(appview.Batch{Missed: true}, time.Now())
	}
}

// Do not recompute every viewer's map on each export. A slow reader of
// history never owns the hub lock or delays other instances.
func (w *applicationWatch) refreshTelemetry() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case now := <-t.C:
			w.records.Lock()
			w.hub.mu.Lock()
			collecting := w.collecting
			w.hub.mu.Unlock()
			if !collecting {
				w.records.Unlock()
				continue
			}
			m := w.store.Summary(now)
			w.hub.mu.Lock()
			if w.collecting {
				w.summary = m
				w.publishLocked()
			}
			w.hub.mu.Unlock()
			w.records.Unlock()
		}
	}
}
