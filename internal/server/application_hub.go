package server

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/server/telemetry"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type applicationKey struct{ fleet, instance string }

// One helper per viewed or collecting instance. The lock protects membership and the
// published views. Neither exec nor sending to a viewer holds it.
type applicationHub struct {
	mu           sync.Mutex
	watches      map[applicationKey]*applicationWatch
	histories    map[applicationKey]*applicationHistory
	closed       bool
	wg           sync.WaitGroup
	memoryMu     sync.Mutex
	preferenceMu sync.Mutex

	// Start requests belong to a particular instance run. The poller only
	// updates the queue. Reading preferences and starting helpers run off it.
	bgCtx    context.Context
	cancel   context.CancelFunc
	pending  map[applicationKey]*collectionChange
	draining bool

	linger, retry time.Duration
	open          func(context.Context, *fleet.Instance, applicationLaunch) (io.ReadWriteCloser, error)
	stage         func(context.Context, *fleet.Instance) (home bool, err error)
	siblings      func(context.Context, appview.Config, []byte, <-chan appview.Command, func(appview.Event) error) error
}

func newApplicationHub() *applicationHub {
	return &applicationHub{
		watches:   make(map[applicationKey]*applicationWatch),
		histories: make(map[applicationKey]*applicationHistory),
		linger:    4 * time.Second, retry: time.Second,
		open: openApplication, stage: stageApplication, siblings: appview.WatchSiblings,
	}
}

// An instance can outlive its last viewer and its discovery helper. Only
// the bounded store and its summary need to survive that interval.
type applicationHistory struct {
	inst       *fleet.Instance
	store      *telemetry.Store
	summary    telemetry.Summary
	mode       collectionMode
	lastEngine string // last discovery for this run, while the helper is idle
}

type applicationWatch struct {
	*applicationHistory
	hub    *applicationHub
	key    applicationKey
	ctx    context.Context
	cancel context.CancelFunc

	viewers  map[*applicationViewer]bool
	idle     *time.Timer
	contexts []string
	changed  chan struct{}

	helper, host         *applicationSource
	main, siblings, view *appview.View
	records              sync.Mutex // serialize in-flight exports with turning collection off
	corrections          map[string]applicationKind
}

type applicationViewer struct {
	w        *applicationWatch
	contexts []string
	wake     chan struct{}
}

func (w *applicationHistory) matches(inst *fleet.Instance) bool {
	return w != nil && sameApplicationRun(w.inst, inst)
}

func sameApplicationRun(prev, inst *fleet.Instance) bool {
	return inst != nil && inst.Status == fleet.StatusRunning && prev.ContainerID == inst.ContainerID &&
		prev.CreatedAt.Equal(inst.CreatedAt) && prev.WorkspaceDir == inst.WorkspaceDir && prev.Backend == inst.Backend
}

// A one-shot map reader shares discovery with the panel but never counts
// as opening it. In particular it must not start a telemetry receiver.
func (h *applicationHub) join(ctx context.Context, key applicationKey, inst *fleet.Instance, contexts []string, panel bool) (*applicationViewer, error) {
	if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
		return nil, status.Error(codes.FailedPrecondition, "Start the instance first.")
	}
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	mode, err := viewerCollection(key, inst, panel)
	if err != nil {
		return nil, err
	}
	if mode.collecting() {
		h.resumeHistory(key, inst)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if panel {
		delete(h.pending, key)
	}
	if h.closed || ctx.Err() != nil {
		return nil, status.Error(codes.Unavailable, "The daemon is stopping.")
	}
	w := h.ensureLocked(ctx, key, inst, mode)
	w.cancelIdleLocked()
	v := &applicationViewer{w: w, contexts: contexts, wake: make(chan struct{}, 1)}
	w.viewers[v] = true
	w.selectContextsLocked()
	v.wake <- struct{}{}
	return v, nil
}

func (h *applicationHub) ensureLocked(ctx context.Context, key applicationKey, inst *fleet.Instance, mode collectionMode) *applicationWatch {
	w := h.watches[key]
	if w != nil && !w.matches(inst) {
		w.stopLocked()
		w = nil
	}
	if w == nil {
		history := h.histories[key]
		if !history.matches(inst) {
			history = &applicationHistory{inst: inst, store: telemetry.New(telemetry.DefaultBytes, time.Now())}
			h.histories[key] = history
		}
		history.mode = mode
		bg, cancel := context.WithCancel(ctx)
		initial := appview.NewView(&fleetgrpc.AppSources{Engine: "none", Helper: "starting"})
		w = &applicationWatch{
			hub: h, key: key, applicationHistory: history,
			ctx: bg, cancel: cancel, main: initial, view: initial,
			viewers: make(map[*applicationViewer]bool), changed: make(chan struct{}, 1),
		}
		w.publishLocked()
		h.watches[key] = w
		h.wg.Go(w.run)
	} else if mode.collecting() {
		w.setModeLocked(mode)
	}
	return w
}

func (w *applicationWatch) cancelIdleLocked() {
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
}

func (v *applicationViewer) leave() {
	w := v.w
	h := w.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(w.viewers, v)
	if w.ctx.Err() != nil {
		return
	}
	w.selectContextsLocked()
	w.idleLocked()
}

func (w *applicationWatch) idleLocked() {
	if len(w.viewers) != 0 || w.mode.collecting() || w.idle != nil {
		return
	}
	// Only discovery without collection idles out after a panel switch.
	h := w.hub
	var idle *time.Timer
	idle = time.AfterFunc(h.linger, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if w.idle == idle {
			w.stopLocked()
		}
	})
	w.idle = idle
}

func (w *applicationWatch) selectContextsLocked() {
	set := make(map[string]bool)
	for v := range w.viewers {
		for _, c := range v.contexts {
			set[c] = true
		}
	}
	next := slices.Sorted(maps.Keys(set))
	if !slices.Equal(w.contexts, next) {
		w.contexts = next
		select {
		case w.changed <- struct{}{}:
		default:
		}
	}
}

func (w *applicationWatch) settings() ([]string, bool) {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return w.contexts, w.mode.collecting()
}

func (w *applicationWatch) stopLocked() {
	w.cancelIdleLocked()
	if w.view.Sources.Helper == "ready" {
		w.lastEngine = w.view.Sources.Engine
	}
	w.cancel()
	delete(w.hub.watches, w.key)
}

func (h *applicationHub) onState(st *state.State) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	// Index once. A fleet can have hundreds of watches after auto-start.
	running := make(map[applicationKey]*fleet.Instance)
	for name, f := range st.Fleets {
		if len(h.histories) == 0 && len(h.pending) == 0 && !f.Settings.AutoStartTelemetry {
			continue
		}
		for _, inst := range f.Instances {
			if inst.Status == fleet.StatusRunning && inst.ContainerID != "" {
				running[applicationKey{name, inst.Name}] = inst
			}
		}
	}
	for key, history := range h.histories {
		if !history.matches(running[key]) {
			delete(h.histories, key)
			w := h.watches[key]
			if w == nil {
				continue
			}
			w.stopLocked()
			if w.mode == collectionOn {
				h.retireLocked(key, w.inst)
			}
		}
	}
	h.queueCollectionLocked(st, running)
}

func (h *applicationHub) close() {
	h.mu.Lock()
	h.closed = true
	if h.cancel != nil {
		h.cancel()
	}
	for _, w := range h.watches {
		w.stopLocked()
	}
	clear(h.histories)
	h.mu.Unlock()
	h.wg.Wait()
}

func (w *applicationWatch) progress(helper, detail string) {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	v := w.main.Clone()
	v.Sources = proto.CloneOf(v.Sources)
	v.Sources.Helper, v.Sources.Detail = helper, detail
	w.main = v
	w.publishLocked()
}

func (w *applicationWatch) publishLocked() {
	v := w.main.Clone()
	v.Sources = proto.CloneOf(v.Sources)
	// With the host socket mounted in the instance, its own filtered
	// observation already contains the siblings. Wait for that first
	// answer so a fast host cannot show them briefly under different ids.
	if s := w.siblings; s != nil && w.helper != nil && v.Sources.Engine != "shared" {
		maps.Copy(v.Groups, s.Groups)
		maps.Copy(v.Nodes, s.Nodes)
		maps.Copy(v.Edges, s.Edges)
		if v.Sources.Engine == "none" && len(s.Nodes) != 0 {
			v.Sources.Engine = "shared"
			if v.Sources.Detail == "" {
				v.Sources.Detail = "Fleet sees Compose services through the host. A shell in a service needs a Docker socket in the instance."
			}
			v.Sources.TelemetryDetail = appview.SharedTelemetryDetail
		}
		if detail := s.Sources.GetDetail(); detail != "" {
			v.Sources.Detail = strings.TrimSpace(v.Sources.Detail + " " + detail)
		}
	}
	if w.mode.collecting() {
		w.summary.Apply(v)
	} else {
		w.inactiveSources(v.Sources)
	}
	keepSockets := v.Sources.Engine == "own" && v.Sources.Helper == "ready"
	if !w.mode.collecting() || !keepSockets {
		for id, edge := range v.Edges {
			if edge.Source == "traces" || edge.Source == "sockets" && !keepSockets {
				delete(v.Edges, id)
			}
		}
	}
	w.view = w.corrected(v)
	for viewer := range w.viewers {
		select {
		case viewer.wake <- struct{}{}:
		default:
		}
	}
}

const siblingPrefix = "host/"

// Identically named projects may exist on the two engines. Namespace
// the daemon's objects, including references and action/log targets.
func siblingView(v *appview.View) *appview.View {
	out := appview.NewView(v.Sources)
	for _, entry := range v.Groups {
		g := proto.CloneOf(entry)
		g.Id = siblingPrefix + g.Id
		out.Groups[g.Id] = g
	}
	for _, entry := range v.Nodes {
		n := proto.CloneOf(entry)
		n.Id, n.Group = siblingPrefix+n.Id, siblingPrefix+n.Group
		out.Nodes[n.Id] = n
	}
	for _, entry := range v.Edges {
		e := proto.CloneOf(entry)
		e.Id, e.From, e.To = siblingPrefix+e.Id, siblingPrefix+e.From, siblingPrefix+e.To
		out.Edges[e.Id] = e
	}
	return out
}
