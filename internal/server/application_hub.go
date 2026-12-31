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
	closed       bool
	wg           sync.WaitGroup
	memoryMu     sync.Mutex
	preferenceMu sync.Mutex

	linger, retry time.Duration
	open          func(context.Context, *fleet.Instance, applicationLaunch) (io.ReadWriteCloser, error)
	stage         func(context.Context, *fleet.Instance) (home bool, err error)
	siblings      func(context.Context, appview.Config, []byte, <-chan appview.Command, func(appview.Event) error) error
}

func newApplicationHub() *applicationHub {
	return &applicationHub{
		watches: make(map[applicationKey]*applicationWatch),
		linger:  4 * time.Second, retry: time.Second,
		open: openApplication, stage: stageApplication, siblings: appview.WatchSiblings,
	}
}

type applicationWatch struct {
	hub    *applicationHub
	key    applicationKey
	inst   *fleet.Instance
	ctx    context.Context
	cancel context.CancelFunc

	viewers  map[*applicationViewer]bool
	idle     *time.Timer
	contexts []string
	changed  chan struct{}

	helper, host         *applicationSource
	main, siblings, view *appview.View
	store                *telemetry.Store
	summary              telemetry.Summary
	corrections          map[string]applicationKind
}

type applicationViewer struct {
	w        *applicationWatch
	contexts []string
	wake     chan struct{}
}

func (w *applicationWatch) matches(inst *fleet.Instance) bool {
	return inst != nil && inst.Status == fleet.StatusRunning && w.inst.ContainerID == inst.ContainerID &&
		w.inst.CreatedAt.Equal(inst.CreatedAt) && w.inst.WorkspaceDir == inst.WorkspaceDir && w.inst.Backend == inst.Backend
}

func (h *applicationHub) join(ctx context.Context, key applicationKey, inst *fleet.Instance, contexts []string) (*applicationViewer, error) {
	if inst.Status != fleet.StatusRunning || inst.ContainerID == "" {
		return nil, status.Error(codes.FailedPrecondition, "Start the instance first.")
	}
	h.preferenceMu.Lock()
	defer h.preferenceMu.Unlock()
	enabled, err := firstOpen(key, inst)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || ctx.Err() != nil {
		return nil, status.Error(codes.Unavailable, "The daemon is stopping.")
	}
	w := h.ensureLocked(ctx, key, inst, enabled)
	w.cancelIdleLocked()
	v := &applicationViewer{w: w, contexts: contexts, wake: make(chan struct{}, 1)}
	w.viewers[v] = true
	w.selectContextsLocked()
	v.wake <- struct{}{}
	return v, nil
}

func (h *applicationHub) ensureLocked(ctx context.Context, key applicationKey, inst *fleet.Instance, enabled bool) *applicationWatch {
	w := h.watches[key]
	if w != nil && !w.matches(inst) {
		w.stopLocked()
		w = nil
	}
	if w == nil {
		bg, cancel := context.WithCancel(ctx)
		initial := appview.NewView(&fleetgrpc.AppSources{Engine: "none", Helper: "starting"})
		w = &applicationWatch{
			hub: h, key: key, inst: inst, ctx: bg, cancel: cancel, main: initial, view: initial,
			viewers: make(map[*applicationViewer]bool), changed: make(chan struct{}, 1),
		}
		if enabled {
			w.store = telemetry.New(telemetry.DefaultBytes, time.Now())
		}
		w.publishLocked()
		h.watches[key] = w
		h.wg.Go(w.run)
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
	if len(w.viewers) != 0 || w.store != nil || w.idle != nil {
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
	return w.contexts, w.store != nil
}

func (w *applicationWatch) stopLocked() {
	w.cancelIdleLocked()
	w.cancel()
	delete(w.hub.watches, w.key)
}

func (h *applicationHub) onState(st *state.State) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, w := range h.watches {
		var inst *fleet.Instance
		if f := st.Fleets[key.fleet]; f != nil {
			inst, _ = f.GetInstance(key.instance)
		}
		if !w.matches(inst) {
			w.stopLocked()
			if w.store != nil {
				h.wg.Go(w.retireCollection)
			}
		}
	}
}

func (h *applicationHub) close() {
	h.mu.Lock()
	h.closed = true
	for _, w := range h.watches {
		w.stopLocked()
	}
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
	if w.store != nil {
		w.summary.Apply(v)
	} else {
		v.Sources.Telemetry, v.Sources.StandIn, v.Sources.TelemetryDetail = "off", "", ""
		v.Sources.UnservedTarget, v.Sources.Waiting, v.Sources.HasTraces = nil, proto.Bool(false), proto.Bool(false)
		v.Sources.Sampled, v.Sources.Missed = false, false
		for id, edge := range v.Edges {
			if edge.Source == "sockets" || edge.Source == "traces" {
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
