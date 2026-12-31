package appview

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"google.golang.org/protobuf/proto"
)

// SharedTelemetryDetail applies equally to a mounted socket and to
// Compose siblings observed from the host.
const SharedTelemetryDetail = "Fleet cannot isolate telemetry on this shared Docker engine."

// The Docker event reader can revoke a receiver without waiting for the
// map debounce, a stats request, the next heartbeat or a writable stdout.
type withdrawal struct {
	spec   tapSpec
	cancel context.CancelFunc
	handover
}

// A create may precede both Docker assigning the replacement's address
// and the next scoped inventory. Stop acknowledging immediately. Only
// the inventory can authorize a destination for cached addresses.
type handover struct {
	withdraw chan struct{}
	target   chan []netip.Addr
}

func (h handover) request() {
	select {
	case h.withdraw <- struct{}{}:
	default:
	}
}

type withdrawalGuard struct {
	current  atomic.Pointer[[]withdrawal]
	mu       sync.Mutex
	stopping map[string]bool
}

func reloadSignal(e dockerEvent) bool {
	switch strings.TrimPrefix(e.Actor.Attributes["signal"], "SIG") {
	case "1", "10", "12", "HUP", "USR1", "USR2",
		"18", "19", "20", "21", "22", "CONT", "STOP", "TSTP", "TTIN", "TTOU":
		return true
	}
	return false
}

func (g *withdrawalGuard) event(ctx context.Context, d *dockerAPI, e dockerEvent) {
	// Compose can remove the collector while an app is still flushing
	// its last batch. Remember termination even when there is no stand-in
	// yet. An inspect can still report "running" during this interval.
	switch e.Action {
	case "kill":
		if reloadSignal(e) {
			return
		}
		g.mu.Lock()
		if g.stopping == nil {
			g.stopping = make(map[string]bool)
		}
		g.stopping[e.ID] = true
		g.mu.Unlock()
	case "start", "die", "destroy", "stop":
		g.mu.Lock()
		delete(g.stopping, e.ID)
		g.mu.Unlock()
	}
	active := g.current.Load()
	if active == nil || len(*active) == 0 {
		return
	}
	switch e.Action {
	case "kill", "stop", "die", "disconnect", "destroy":
		for _, w := range *active {
			if w.spec.members[e.ID] {
				w.cancel()
			}
		}
	case "create":
		// Docker includes network aliases in inspect even before start.
		// Inspect only the names, never the new process's env or argv.
		ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		var created struct {
			dockerMeta
			Name string
		}
		if d.get(ctx, "/containers/"+e.ID+"/json", &created) != nil || created.ID != e.ID {
			return
		}
		for _, w := range *active {
			n, ok := created.NetworkSettings.Networks[w.spec.network]
			if !ok {
				n, ok = created.NetworkSettings.Networks[w.spec.mode]
			}
			if ok && (n.named(w.spec.alias) || strings.EqualFold(strings.TrimPrefix(created.Name, "/"), w.spec.alias) ||
				strings.EqualFold(e.Actor.Attributes[dockerComposeLabel+"service"], w.spec.alias)) {
				w.request()
			}
		}
	}
}

func (g *withdrawalGuard) draining(s tapSpec) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id := range g.stopping {
		if s.members[id] {
			return true
		}
	}
	return false
}

type captureWatch struct {
	ctx       context.Context
	wg        *sync.WaitGroup
	guard     withdrawalGuard
	api       *dockerAPI
	drivers   map[string]string
	plan      capturePlan
	jobs      map[string]*captureJob
	retry     map[string]captureRetry
	progress  chan captureProgress
	queue     *tap.Queue
	console   *console
	reader    *socketReader
	readAfter time.Time
	samples   chan socketResult
	risk      handoverRisk
}

const InterruptedHandover = "The old telemetry address closed early. Apps still using it may miss exports until they look it up again."

// A warning is relevant only to live exporters on the affected bridge
// and only for the remainder of the cached-address drain window.
type handoverRisk struct {
	network, alias string
	until          time.Time
}

func (w *captureWatch) interrupted(j *captureJob) {
	if !j.ready || j.spec.alias == "" {
		return
	}
	until := j.until
	if until.IsZero() {
		until = time.Now().Add(tap.DrainLimit)
	}
	w.risk = handoverRisk{network: j.spec.mode, alias: j.spec.alias, until: until}
}

func (r handoverRisk) applies(engine engineUpdate) bool {
	if !time.Now().Before(r.until) {
		return false
	}
	for _, c := range engine.Containers {
		if !isLive(c.Node) || !slices.ContainsFunc(c.Exporter.endpoints, func(e endpoint) bool { return e.alias && e.host == r.alias }) {
			continue
		}
		for _, n := range c.Networks {
			if n.NetworkID == r.network {
				return true
			}
		}
	}
	return false
}

type captureRetry struct {
	after time.Time
	dns   bool
}

type captureJob struct {
	spec    tapSpec
	cancel  context.CancelFunc
	changes chan tap.Scope
	ready   bool
	handover
	collector string
	addresses []netip.Addr
	until     time.Time
}

type captureProgress struct {
	key             string
	job             *captureJob
	ready, canceled bool
	err             error
}

func newCaptureWatch(ctx context.Context, wg *sync.WaitGroup) *captureWatch {
	return &captureWatch{ctx: ctx, wg: wg, jobs: make(map[string]*captureJob), retry: make(map[string]captureRetry),
		progress: make(chan captureProgress, 16), queue: tap.NewQueue(), console: newConsole(), samples: make(chan socketResult)}
}

func (w *captureWatch) update(enabled bool, engine engineUpdate) {
	previous := w.plan.owners
	switched := engine.Engine != "own" || w.api != engine.api
	if switched {
		previous = nil
		w.sampleSidecar(engineUpdate{})
		w.risk = handoverRisk{}
	}
	if switched || !enabled && w.plan.specs != nil {
		for key, job := range w.jobs {
			if !switched && !job.until.IsZero() {
				w.interrupted(job)
			}
			job.cancel()
			delete(w.jobs, key)
		}
		w.guard.current.Store(nil)
		w.api = nil
		w.drivers = nil
		w.plan = capturePlan{}
		clear(w.retry)
		w.queue = tap.NewQueue()
		w.console.follow(w.ctx, w.wg, nil)
		w.console = newConsole()
	}
	if !enabled {
		if engine.Engine == "own" && engine.api != nil {
			w.api = engine.api
			now := time.Now()
			if engine.sidecar {
				// The sidecar's PIDs do not refer to our /proc. Its
				// networkless reader is independent of packet capture.
				w.plan = capturePlan{owners: previous.observe(engine.Containers, now)}
				w.sampleSidecar(engine)
			} else {
				w.plan, _ = socketPlan(engine.Containers, readTables("/proc", engine.Containers, now), previous, now)
			}
		}
		return
	}
	switch engine.Engine {
	case "own":
		w.api = engine.api
	case "shared":
		// Another project can join a verified sender's network namespace.
		// Its traffic then has the same IP, MAC and socket tables, even
		// at a verified collector. A project bridge also publishes aliases
		// to later joiners before we can act on the network event.
		w.plan.detail = SharedTelemetryDetail
		return
	default:
		w.plan.detail = "Telemetry needs access to a container engine in the instance."
		return
	}
	if w.api == nil {
		return
	}
	w.console.follow(w.ctx, w.wg, engine.Containers)
	if w.newNetwork(engine.Containers) {
		var networks []struct{ ID, Driver string }
		ctx, cancel := context.WithTimeout(w.ctx, time.Second)
		err := w.api.get(ctx, "/networks", &networks)
		cancel()
		if err == nil {
			w.drivers = make(map[string]string)
			for _, n := range networks {
				w.drivers[n.ID] = n.Driver
			}
		}
	}
	now := time.Now()
	var tables []socketTable
	if engine.sidecar {
		tables = make([]socketTable, len(engine.Containers))
	} else {
		tables = readTables("/proc", engine.Containers, now)
	}
	w.plan = captureFor(engine.Containers, tables, w.drivers, previous, now)
	w.sampleSidecar(engine)
	w.reconcile(engine)
}

func (w *captureWatch) newNetwork(cs []container) bool {
	for _, c := range cs {
		for _, n := range c.Networks {
			if n.NetworkID != "" && w.drivers[n.NetworkID] == "" {
				return true
			}
		}
	}
	return false
}

func (w *captureWatch) reconcile(engine engineUpdate) {
	for key, s := range w.plan.specs {
		if s.alias != "" && (engine.reserved[networkName{s.network, s.alias}] ||
			engine.reserved[networkName{s.network, ""}] || w.guard.draining(s)) {
			delete(w.plan.specs, key)
			w.plan.note(s.alias, s.scope.Ports...)
		}
	}
	// Running scopes are replaced in place, preserving open TCP streams.
	// A joined namespace or different set of listening ports needs a restart.
	for key, j := range w.jobs {
		next, ok := w.plan.specs[key]
		if !ok && j.spec.alias != "" && !w.guard.draining(j.spec) && j.canDrain(engine) {
			continue
		}
		if !ok || j.collector != "" || next.alias != "" && (!slices.Equal(j.spec.scope.Ports, next.scope.Ports) || !engine.events) {
			w.interrupted(j)
			j.cancel()
			delete(w.jobs, key)
			continue
		}
		if !j.spec.scope.Equal(next.scope) {
			select {
			case <-j.changes:
			default:
			}
			j.changes <- next.scope
		}
		j.spec = next
	}
	for key := range w.retry {
		if _, ok := w.plan.specs[key]; !ok {
			delete(w.retry, key)
		}
	}
	for key, s := range w.plan.specs {
		if s.alias != "" && !engine.events {
			continue
		}
		j := w.jobs[key]
		if j == nil && !time.Now().Before(w.retry[key].after) {
			if s.alias != "" && (engine.receivers[s.name("")] || !w.observing(s)) {
				continue
			}
			j = w.start(key, s, engine.userns)
			w.jobs[key] = j
		}
	}
	var active []withdrawal
	for _, j := range w.jobs {
		if j.spec.alias != "" {
			active = append(active, withdrawal{j.spec, j.cancel, j.handover})
		}
	}
	w.guard.current.Store(&active)
}

// Keep an existing receiver only for a unique, visible replacement on
// exactly the same bridge. A second observer can never start a relay.
func (j *captureJob) canDrain(engine engineUpdate) bool {
	s := j.spec
	if j.target == nil || !j.ready || !engine.events || engine.reserved[networkName{s.network, ""}] ||
		engine.reserved[networkName{s.network, s.alias}] {
		return false
	}
	var id string
	var dst dockerNetwork
	members := 0
	for _, c := range engine.Containers {
		n, ok := c.Networks[s.network]
		if s.members[c.ID] {
			if !isLive(c.Node) || n.NetworkID != s.mode {
				return false
			}
			members++
		}
		if !ok || !n.named(s.alias) && !strings.EqualFold(c.Node.Name, s.alias) {
			continue
		}
		if id != "" || !isLive(c.Node) || n.NetworkID != "" && n.NetworkID != s.mode {
			return false
		}
		id, dst = c.ID, n
	}
	if id == "" || members != len(s.members) {
		return false
	}
	ips := dst.addresses()
	if j.collector != "" {
		return j.collector == id && slices.Equal(j.addresses, ips)
	}
	if j.until.IsZero() {
		j.until = time.Now().Add(tap.DrainLimit)
	}
	j.request()
	if dst.NetworkID == s.mode && len(ips) != 0 {
		j.collector, j.addresses = id, ips
		j.spec.members = maps.Clone(s.members)
		j.spec.members[id] = true
		j.target <- ips
		close(j.target)
	}
	// A created but unstarted container has no address yet. The
	// receiver bounds this wait independently of the inventory.
	return true
}

// Wait for the passive tap before acknowledging any export ourselves.
func (w *captureWatch) observing(s tapSpec) bool {
	for _, j := range w.jobs {
		if j.spec.alias != "" || !j.ready {
			continue
		}
		for ip := range s.scope.Sources {
			if j.spec.scope.Sources[ip] != "" {
				return true
			}
		}
	}
	return false
}

func (w *captureWatch) start(key string, s tapSpec, userns bool) *captureJob {
	ctx, cancel := context.WithCancel(w.ctx)
	j := &captureJob{spec: s, cancel: cancel, changes: make(chan tap.Scope, 1)}
	if s.alias != "" {
		j.withdraw = make(chan struct{}, 1)
		j.target = make(chan []netip.Addr, 1)
	}
	api, q := w.api, w.queue
	w.wg.Go(func() {
		defer cancel()
		report := publisher(w.ctx, w.progress)
		err := api.runTap(ctx, s, userns, j.changes, j.handover, func(r tap.Record) {
			if r.Ready {
				report(captureProgress{key: key, job: j, ready: true})
				return
			}
			if ctx.Err() == nil {
				q.Push(r)
			}
		})
		report(captureProgress{key: key, job: j, canceled: ctx.Err() != nil, err: err})
	})
	return j
}

func (w *captureWatch) changed(c captureProgress, engine engineUpdate) {
	if w.jobs[c.key] != c.job {
		return
	}
	if c.ready {
		c.job.ready = true
		delete(w.retry, c.key)
	} else {
		delete(w.jobs, c.key)
		if c.err != nil || c.canceled {
			w.interrupted(c.job)
		}
		// Relisting the engine after the event will establish whether the
		// endpoint is still missing. Never race a user start on stale data.
		retry := captureRetry{after: time.Now().Add(2 * time.Second)}
		if errors.Is(c.err, errDNS) {
			retry = captureRetry{after: time.Now().Add(time.Minute), dns: true}
		}
		w.retry[c.key] = retry
		if !c.canceled && !errors.Is(c.err, errReserved) && c.job.spec.alias == "" {
			w.queue.Push(tap.Record{Missed: true})
		}
	}
	w.reconcile(engine)
}

func (w *captureWatch) valid(r tap.Record) bool {
	if r.Missed && r.Node == "" && len(r.Body) == 0 {
		return true
	}
	for _, j := range w.jobs {
		if j.spec.alias == "" && r.Node != "" && j.spec.scope.Sender(r.Source, r.Destination.Port()) == r.Node {
			return true
		}
	}
	return false
}

func (w *captureWatch) apply(v *View, engine engineUpdate) {
	p := &w.plan
	v.sockets(w.socketLinks(engine))
	s := v.Sources
	s.Telemetry = "none-seen"
	s.Sampled = p.sampled
	s.TelemetryDetail = p.detail
	if w.reader != nil && w.reader.reply.Partial {
		s.TelemetryDetail = "Fleet could not read all connections in the Docker sidecar."
	}
	unserved := p.unserved
	listening := false
	receivers := make(map[string]bool)
	for key, spec := range p.specs {
		j := w.jobs[key]
		if spec.alias == "" {
			if !w.retry[key].after.IsZero() {
				s.TelemetryDetail = "Fleet could not capture some traffic. Check the Fleet installation and Docker permissions."
				if engine.api != nil && engine.api.libpod != nil {
					s.TelemetryDetail = "Podman could not start capture. Fleet needs access to the bridge network and NET_RAW."
				}
			}
			continue
		}
		// A cached list can still include our own failed probe. It
		// never acquired the name, so do not report it as a receiver.
		if w.retry[key].dns {
			s.TelemetryDetail = "Fleet could not confirm that the receiver name is unused."
			continue
		}
		if j != nil && !j.ready || j == nil && !engine.receivers[spec.name("")] {
			unserved.note(spec.alias, spec.scope.Ports...)
			continue
		}
		// A name in a Docker listing alone does not prove the receiver
		// has finished its probe and opened its sockets.
		listening = listening || j != nil && j.ready
		for _, port := range spec.scope.Ports {
			receivers[spec.alias+":"+strconv.Itoa(int(port))] = true
		}
	}
	s.StandIn = display(strings.Join(slices.Sorted(maps.Keys(receivers)), ", "))
	s.UnservedTarget = nil
	if unserved.target != "" {
		s.UnservedTarget = proto.String(unserved.target)
	}
	switch {
	case p.encrypted:
		s.Telemetry = "encrypted"
	case unserved.missing:
		s.Telemetry = "nothing-listening"
	}
	s.Waiting = proto.Bool(listening && s.Telemetry == "none-seen")
	if s.TelemetryDetail == "" && w.risk.applies(engine) {
		s.TelemetryDetail = InterruptedHandover
	}
}
