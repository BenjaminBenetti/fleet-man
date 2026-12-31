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
	"google.golang.org/protobuf/proto"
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

type collectionMode uint8

const applicationNotStarted = "Open the application panel or enable Auto-start telemetry for the fleet."
const applicationQueued = "Waiting to start telemetry. Retry shortly."

const (
	collectionUnopened collectionMode = iota
	collectionOff                     // explicit opt-out, even across runs
	collectionAuto                    // only while the fleet setting is on
	collectionOn                      // Application opened for this run
)

func (m collectionMode) collecting() bool { return m == collectionAuto || m == collectionOn }

func (a *applicationHistory) inactiveSources(s *fleetgrpc.AppSources) {
	a.summary.Off(s)
	if a.mode == collectionUnopened {
		s.TelemetryDetail = applicationNotStarted
	}
}

// Discovery can finish before the staggered collection queue reaches this
// instance. Qualify the snapshot at read time, without changing the shared
// map or overriding an explicit opt-out.
func (h *applicationHub) querySourcesLocked(key applicationKey, inst *fleet.Instance, src *fleetgrpc.AppSources) *fleetgrpc.AppSources {
	c := h.pending[key]
	if src.TelemetryDetail == applicationNotStarted && c != nil && c.mode.collecting() && sameApplicationRun(c.inst, inst) {
		src = proto.CloneOf(src)
		src.Telemetry, src.TelemetryDetail = "none-seen", applicationQueued
	}
	return src
}

func viewerCollection(key applicationKey, inst *fleet.Instance, panel bool) (collectionMode, error) {
	p, err := preference(key, inst)
	if err != nil {
		return collectionUnopened, err
	}
	if p != nil && p.Off {
		return collectionOff, nil
	}
	if !panel {
		return collectionUnopened, nil
	}
	if p != nil && p.Container == inst.ContainerID {
		return collectionOn, nil
	}
	return collectionOn, savePreference(key, inst, true)
}

// Called off the state-poller loop. Do not erase a subsequent open or a
// user choice made while this instance was stopping.
func (h *applicationHub) retireLocked(key applicationKey, inst *fleet.Instance) {
	h.wg.Go(func() {
		h.preferenceMu.Lock()
		defer h.preferenceMu.Unlock()
		h.mu.Lock()
		w := h.watches[key]
		active := w != nil && w.mode == collectionOn
		h.mu.Unlock()
		if active {
			return
		}
		if p, _ := preference(key, inst); p != nil && !p.Off && p.Container == inst.ContainerID {
			_ = os.Remove(key.preferencePath())
		}
	})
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
		h.mu.Lock()
		w := h.watches[key]
		auto := w != nil && w.matches(inst) && w.mode == collectionAuto
		h.mu.Unlock()
		if !auto {
			return nil, status.Error(codes.FailedPrecondition, "Open the application panel first.")
		}
	}
	if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
		return nil, status.Error(codes.FailedPrecondition, "Start the instance first.")
	}
	if err := savePreference(key, inst, r.Enabled); err != nil {
		return nil, err
	}
	if r.Enabled {
		h.resumeHistory(key, inst)
	}
	h.mu.Lock()
	if h.closed || s.bgCtx.Err() != nil {
		h.mu.Unlock()
		return nil, status.Error(codes.Unavailable, "The daemon is stopping.")
	}
	delete(h.pending, key)
	if r.Enabled {
		h.ensureLocked(s.bgCtx, key, inst, collectionOn)
		h.mu.Unlock()
	} else if w := h.watches[key]; w != nil && w.matches(inst) {
		w.pauseLocked(collectionOff)
	} else {
		h.mu.Unlock()
	}
	return &fleetgrpc.SetApplicationTelemetryReply{}, nil
}

// The preference lock serializes changes. Never hold the hub lock while
// waiting for an ongoing history search or export.
func (h *applicationHub) resumeHistory(key applicationKey, inst *fleet.Instance) {
	h.mu.Lock()
	history := h.histories[key]
	resume := history.matches(inst) && !history.mode.collecting()
	h.mu.Unlock()
	if resume {
		history.store.Resume(time.Now())
	}
}

func (w *applicationWatch) setModeLocked(mode collectionMode) {
	changed := w.mode.collecting() != mode.collecting()
	w.mode = mode
	if !changed {
		return
	}
	if mode.collecting() {
		w.cancelIdleLocked()
	}
	select {
	case w.changed <- struct{}{}:
	default:
	}
	w.publishLocked()
	w.idleLocked()
}

// pauseLocked drops the hub lock. Subsequent batches see collection
// disabled. Wait for the one already being decoded before clearing rates.
func (w *applicationWatch) pauseLocked(mode collectionMode) {
	h := w.hub
	wasCollecting := w.mode.collecting()
	w.setModeLocked(mode)
	h.mu.Unlock()
	if !wasCollecting {
		return
	}
	w.records.Lock()
	m := w.store.Pause()
	w.records.Unlock()
	h.mu.Lock()
	w.summary = m
	if h.watches[w.key] == w {
		w.publishLocked()
	}
	h.mu.Unlock()
}

var queryTraceID = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)

func (s *service) QueryApplicationTelemetry(ctx context.Context, r *fleetgrpc.QueryApplicationTelemetryRequest) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
	return s.queryApplicationTelemetry(ctx, r, nil)
}

func (s *service) queryApplicationTelemetry(ctx context.Context, r *fleetgrpc.QueryApplicationTelemetryRequest, cursors *telemetry.TraceCursors) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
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
	reply, err := store.QueryPage(ctx, r, cursors)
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
		sources := &fleetgrpc.AppSources{Telemetry: "none-seen", TelemetryDetail: applicationNotStarted}
		if p != nil && p.Off {
			sources.Telemetry, sources.TelemetryDetail = "off", ""
		}
		if inst.Status == fleet.StatusStopped {
			sources.TelemetryDetail = "The instance is stopped. Start it first."
		} else if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
			sources.TelemetryDetail = "The instance is not running. Collection requires a running instance."
		}
		h.mu.Lock()
		sources = h.querySourcesLocked(key, inst, sources)
		h.mu.Unlock()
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
		sources.Engine = history.lastEngine
		history.inactiveSources(sources)
	}
	sources = h.querySourcesLocked(key, inst, sources)
	h.mu.Unlock()
	if sources.Telemetry != "off" {
		history.store.UpdateSources(time.Now(), sources)
	}
	reply.Sources = sources
	return reply, nil
}

func (s *applicationSource) collection() *telemetry.Store {
	w := s.w
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	// Node ids can be the same on a private engine and a shared one.
	// Only the current private source can contribute background records.
	if w.helper != s || w.ctx.Err() != nil || !w.mode.collecting() || s.view.Sources.GetEngine() != "own" {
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
		if store.Add(b, now) {
			s.w.publishTelemetry(now)
		}
	}
}

func (w *applicationWatch) missedTelemetry() {
	w.records.Lock()
	defer w.records.Unlock()
	w.hub.mu.Lock()
	collecting := w.mode.collecting() && w.main.Sources.GetEngine() == "own"
	w.hub.mu.Unlock()
	if collecting {
		w.store.Add(appview.Batch{Missed: true}, time.Now())
	}
}

// Called with records locked. A slow reader of history never owns the
// hub lock or delays other instances.
func (w *applicationWatch) publishTelemetry(now time.Time) {
	m := w.store.Summary(now)
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	if w.mode.collecting() {
		w.summary = m
		w.publishLocked()
	}
}

// After the first export, batch measurements across all viewers.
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
			collecting := w.mode.collecting()
			w.hub.mu.Unlock()
			if collecting {
				w.publishTelemetry(now)
			}
			w.records.Unlock()
		}
	}
}
