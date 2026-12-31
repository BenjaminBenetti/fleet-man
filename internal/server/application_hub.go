package server

import (
	"context"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type applicationKey struct{ fleet, instance string }

// One helper per viewed instance. The lock protects membership and the
// published views. Neither exec nor sending to a viewer holds it.
type applicationHub struct {
	mu       sync.Mutex
	watches  map[applicationKey]*applicationWatch
	closed   bool
	wg       sync.WaitGroup
	memoryMu sync.Mutex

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
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || ctx.Err() != nil {
		return nil, status.Error(codes.Unavailable, "The daemon is stopping.")
	}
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
		h.watches[key] = w
		h.wg.Go(w.run)
	}
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	v := &applicationViewer{w: w, contexts: contexts, wake: make(chan struct{}, 1)}
	w.viewers[v] = true
	w.selectContextsLocked()
	v.wake <- struct{}{}
	return v, nil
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
	if len(w.viewers) != 0 {
		return
	}
	// Keep the helper across brief panel switches. A background collector
	// can retain it here without retaining a viewer or its selected contexts.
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

func (w *applicationWatch) selected() []string {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return w.contexts
}

func (w *applicationWatch) stopLocked() {
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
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
	v := w.main
	// With the host socket mounted in the instance, its own filtered
	// observation already contains the siblings. Wait for that first
	// answer so a fast host cannot show them briefly under different ids.
	if s := w.siblings; s != nil && w.helper != nil && v.Sources.Engine != "shared" && len(s.Nodes) != 0 {
		v = v.Clone()
		maps.Copy(v.Groups, s.Groups)
		maps.Copy(v.Nodes, s.Nodes)
		maps.Copy(v.Edges, s.Edges)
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
