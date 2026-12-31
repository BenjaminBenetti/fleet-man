package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/protobuf/proto"
)

// hub is the server's single-goroutine owner of the broadcast model: the
// (non-authoritative, in P2) persisted-state cache, the live-runtime sidecar
// map, and the set of Watch subscribers. Everything that reads or mutates that
// state runs as a closure on the `in` channel, so there are no model mutexes and
// ordering is deterministic — in particular a subscriber's registration and its
// initial snapshot happen in ONE turn (the include_initial_state guarantee).
//
// Fan-out is non-blocking and conflating: each subscriber holds a tiny pending
// buffer (newest State wins; runtime merged by key) plus a size-1 notify
// channel. A slow client therefore never stalls the hub loop or other
// subscribers — it just coalesces missed updates into the newest snapshot.
type hub struct {
	questionSources questions.Registry // immutable, also used by workflow actors
	captureScript   string             // compiled once from the same sources for the activity poll

	in   chan func(*hub)
	done chan struct{} // closed when run() returns

	st      *fleetgrpc.State                      // newest persisted snapshot (owned by the loop)
	runtime map[string]*fleetgrpc.InstanceRuntime // key=fleet/instance (owned by the loop; merged in place)
	subs    map[*subscriber]struct{}
	agent   *agentTracker // stateful agent-activity detection (owned by the loop)
	// activityPassAt is when the activity pass whose results the runtime last
	// took started (owned by the loop): activity in h.runtime is at least that
	// fresh. Zero before the first pass.
	activityPassAt time.Time
	// The most recent desktop mutation per instance, so a slow capture
	// cannot undo a create, rename or stop that finished in the meantime.
	desktopRefreshed map[string]time.Time

	// remoteMcp is the latest outbound-MCP-gateway tunnel status (owned by the
	// loop). It is a computed, server-owned value pushed to clients via the Watch
	// RemoteMcpStatus event and cached here so a newly-attached subscriber gets
	// the current status in its initial snapshot. Defaults to DISABLED.
	remoteMcp *fleetgrpc.RemoteMcpStatus
	// sshAddr / sshErr are the "Remote Fleet via SSH" loopback listener's state
	// (owned by the loop). They ride the same RemoteMcpStatus event as the
	// gateway tunnel status, but have a DIFFERENT producer (sshlisten.go vs
	// remote.Manager), so the hub stamps them onto every status it caches or
	// fans out — otherwise the gateway manager's next push would wipe them.
	sshAddr string
	sshErr  string

	// micSources is the attached microphone clients and their capture devices
	// (owned by the loop) — like remoteMcp a server-owned value pushed over
	// Watch and cached for a new subscriber's initial snapshot. Produced by the
	// mic hub (mic.go).
	micSources    *fleetgrpc.MicSources
	outputTargets *fleetgrpc.OutputTargets
	// activeJobs is every in-flight job's summary (owned by the loop), pushed
	// over Watch whenever a job starts, changes step or ends, and cached for a
	// new subscriber's initial snapshot. Produced by the job manager.
	activeJobs *fleetgrpc.ActiveJobs
	// kubeClusters is every Kubernetes connection with its health (owned by
	// the loop), pushed over Watch whenever a record or its health changes
	// and cached for a new subscriber's initial snapshot. Produced by the
	// kube manager (kube_health.go).
	kubeClusters *fleetgrpc.KubeClusters
	// automationStatus is the scheduler's view of the automation agents
	// (owned by the loop), pushed as Watch Event.automation_status and part
	// of the initial snapshot.
	automationStatus *fleetgrpc.AutomationStatus
	// workflowNotes are the latest notifications of the workflows' notify
	// stages, conflatable like the automation status.
	workflowNotes *fleetgrpc.WorkflowNotifications

	// runtimeWanted is true while at least one subscriber asked for runtime;
	// the runtime pollers read it lock-free to gate their expensive work.
	runtimeWanted atomic.Bool
	// statsWantedUntil (unix nanoseconds) keeps the stats poller measuring
	// until then with no runtime watcher: a workflow's memory limit reads it.
	statsWantedUntil atomic.Int64
	// hasSubs is true while at least one Watch subscriber (a TUI) is attached.
	// The control-socket listeners are gated on it (control.go): with no client
	// able to act on a browser.open, the server keeps no control sockets open, so
	// an in-container `fleet launch` correctly reports "not connected to host
	// fleet" rather than silently succeeding into the void. Read lock-free.
	hasSubs atomic.Bool
	// runtimeEdge fires (non-blocking) when runtimeWanted flips false->true, so
	// the live-status poller can do an immediate pass instead of waiting a tick.
	runtimeEdge chan struct{}

	// reprovisioning dedupes in-flight Claude-hook reinstall attempts per
	// containerID (the capture loop fires every few seconds; a reinstall on a
	// slow backend can outlast one tick). Accessed only from the stats/activity
	// poller goroutine + its reinstall goroutines, so its own locking suffices.
	reprovisioning sync.Map

	// backends caches one Backend per running instance (keyed by backend type +
	// container ID; see backendCacheKey) so the runtime pollers reuse it across
	// ticks instead of constructing a fresh one every pass. Reuse is what makes
	// the devcontainer backend's per-container user lookup cache effective: a
	// fresh backend each tick always missed it, re-running a `docker exec ...
	// stat` user probe on every pass. Accessed from the poller goroutines (not
	// the hub loop), so guarded by its own mutex. See backendFor / pruneBackends.
	backendsMu sync.Mutex
	backends   map[string]backend.Backend

	// branches reads instance branches for the branch poller and
	// GetState(fresh_branches), sharing one short-lived cache (branches.go).
	branches *branchResolver

	// stateListeners are told (on the loop; they must not block) of every
	// state the state poller loads that differs from notified, the last one
	// they were told of. Set before the loop runs.
	stateListeners []func(*state.State)
	notified       *fleetgrpc.State
}

func newHub() *hub { return newHubWithQuestionSources(questions.Builtin()) }

func newHubWithQuestionSources(sources questions.Registry) *hub {
	h := &hub{
		in:               make(chan func(*hub), 64),
		done:             make(chan struct{}),
		st:               &fleetgrpc.State{},
		runtime:          make(map[string]*fleetgrpc.InstanceRuntime),
		desktopRefreshed: make(map[string]time.Time),
		subs:             make(map[*subscriber]struct{}),
		agent:            newAgentTrackerWithQuestionSources(sources),
		questionSources:  sources,
		captureScript:    backend.CaptureAllScriptWithQuestions(sources),
		runtimeEdge:      make(chan struct{}, 1),
		remoteMcp:        &fleetgrpc.RemoteMcpStatus{}, // state == UNSPECIFIED (not connected)
		micSources:       &fleetgrpc.MicSources{},
		outputTargets:    &fleetgrpc.OutputTargets{},
		activeJobs:       &fleetgrpc.ActiveJobs{},
		kubeClusters:     &fleetgrpc.KubeClusters{},
		automationStatus: &fleetgrpc.AutomationStatus{},
		workflowNotes:    &fleetgrpc.WorkflowNotifications{},
	}
	h.branches = newBranchResolver(h.readBranch)
	return h
}

// run is the actor loop. It owns all hub mutable state; only closures posted to
// `in` may touch it. It exits when ctx is cancelled (server shutdown), closing
// `done` so blocked posters and Watch pumps unwind.
func (h *hub) run(ctx context.Context) {
	defer close(h.done)
	for {
		select {
		case fn := <-h.in:
			fn(h)
		case <-ctx.Done():
			return
		}
	}
}

// post runs fn on the hub loop. It returns false if the hub has stopped (so
// callers don't block forever during shutdown).
func (h *hub) post(fn func(*hub)) bool {
	select {
	case h.in <- fn:
		return true
	case <-h.done:
		return false
	}
}

// --- loop-only methods (must be called from inside a posted closure) ---

func (h *hub) addSub(sub *subscriber) {
	h.subs[sub] = struct{}{}
	h.recomputeRuntimeWanted()
}

func (h *hub) removeSub(sub *subscriber) {
	delete(h.subs, sub)
	h.recomputeRuntimeWanted()
}

// recomputeRuntimeWanted derives the gate from the live subscriber SET (not a
// hand-maintained counter, which is prone to double-decrement on reconnect),
// and fires the false->true edge.
func (h *hub) recomputeRuntimeWanted() {
	want := false
	for s := range h.subs {
		if s.wantRuntime {
			want = true
			break
		}
	}
	prev := h.runtimeWanted.Swap(want)
	if want && !prev {
		// Polling resumes: nothing seen before the gap is a baseline to diff.
		h.agent.forgetHistory()
		select {
		case h.runtimeEdge <- struct{}{}:
		default:
		}
	}
	// Any attached subscriber is a TUI (CLI uses unary GetState, not Watch), so
	// this tracks "a browser-capable client is connected" for the control gate.
	h.hasSubs.Store(len(h.subs) > 0)
}

// hasSubscribers reports whether any Watch subscriber (a TUI) is currently
// attached. Read lock-free; gates the control-socket listeners.
func (h *hub) hasSubscribers() bool {
	return h.hasSubs.Load()
}

// setState replaces the persisted snapshot and broadcasts it if it actually
// changed. h.st is replaced wholesale (never mutated in place), so the object
// handed to subscribers is safe to share without cloning.
func (h *hub) setState(st *fleetgrpc.State) {
	if proto.Equal(h.st, st) {
		return
	}
	prev := h.st
	h.st = st
	for sub := range h.subs {
		sub.enqueueState(st)
	}
	h.clearEndedDesktops(prev)
}

// broadcastRuntime fans changed runtime entries out to runtime subscribers. The
// entries are cloned because h.runtime values are mutated in place by the
// pollers, and a slow subscriber may still hold a reference to a prior push.
func (h *hub) broadcastRuntime(changed []*fleetgrpc.InstanceRuntime) {
	if len(changed) == 0 {
		return
	}
	for sub := range h.subs {
		if !sub.wantRuntime {
			continue
		}
		cloned := make([]*fleetgrpc.InstanceRuntime, len(changed))
		for i, r := range changed {
			cloned[i] = cloneRuntime(r)
		}
		sub.enqueueRuntime(cloned)
	}
}

func cloneRuntime(r *fleetgrpc.InstanceRuntime) *fleetgrpc.InstanceRuntime {
	return proto.Clone(r).(*fleetgrpc.InstanceRuntime)
}

// broadcastBrowserOpen fans a control-socket browser.open out to every
// subscriber. Discrete events (each open matters), so queued in order rather
// than conflated. Runs on the hub loop.
func (h *hub) broadcastBrowserOpen(ev *fleetgrpc.BrowserOpen) {
	for sub := range h.subs {
		sub.enqueueBrowserOpen(ev)
	}
}

// broadcastFileCopy fans a control-socket file.copy out to every subscriber.
// Discrete like browser opens (each request matters), so queued in order rather
// than conflated. Runs on the hub loop.
func (h *hub) broadcastFileCopy(ev *fleetgrpc.FileCopy) {
	for sub := range h.subs {
		sub.enqueueFileCopy(ev)
	}
}

// broadcastRemoteMcpStatus caches the latest outbound-MCP-tunnel status and fans
// it out to every subscriber. Conflatable (newest status wins, like setState),
// so a no-op transition is dropped and a slow consumer only ever sees the
// current status. Runs on the hub loop.
func (h *hub) broadcastRemoteMcpStatus(st *fleetgrpc.RemoteMcpStatus) {
	if st == nil {
		return
	}
	// Stamp the SSH listener fields onto a copy (the producer's message is not
	// ours to mutate) so the merged status is what gets cached and fanned out.
	st = proto.Clone(st).(*fleetgrpc.RemoteMcpStatus)
	st.SshAddr, st.SshError = h.sshAddr, h.sshErr
	if proto.Equal(h.remoteMcp, st) {
		return
	}
	h.remoteMcp = st
	for sub := range h.subs {
		sub.enqueueRemoteMcp(st)
	}
}

// setSSHStatus records the SSH listener's state and re-broadcasts the merged
// RemoteMcpStatus (the gateway part unchanged). Runs on the hub loop.
func (h *hub) setSSHStatus(addr, errMsg string) {
	h.sshAddr, h.sshErr = addr, errMsg
	h.broadcastRemoteMcpStatus(h.remoteMcp)
}

// broadcastMicSources caches the attached microphone clients and fans them out
// to every subscriber. Conflatable like the remote-MCP status: only the current
// set matters, and an unchanged one is dropped. Runs on the hub loop.
func (h *hub) broadcastMicSources(sources *fleetgrpc.MicSources) {
	if sources == nil || proto.Equal(h.micSources, sources) {
		return
	}
	h.micSources = sources
	for sub := range h.subs {
		sub.enqueueMicSources(sources)
	}
}

func runtimeKey(fleetName, instance string) string { return fleetName + "/" + instance }

func (h *hub) broadcastOutputTargets(targets *fleetgrpc.OutputTargets) {
	if targets == nil || proto.Equal(h.outputTargets, targets) {
		return
	}
	h.outputTargets = targets
	for sub := range h.subs {
		sub.enqueueOutputTargets(targets)
	}
}

// broadcastActiveJobs caches the in-flight jobs and fans them out to every
// subscriber. Conflatable like the microphone clients: only the current set
// matters, and an unchanged one is dropped. Runs on the hub loop.
func (h *hub) broadcastActiveJobs(jobs *fleetgrpc.ActiveJobs) {
	if jobs == nil || proto.Equal(h.activeJobs, jobs) {
		return
	}
	h.activeJobs = jobs
	for sub := range h.subs {
		sub.enqueueActiveJobs(jobs)
	}
}

// broadcastKubeClusters caches the Kubernetes connections with their health
// and fans them out to every subscriber. Conflatable like the in-flight jobs:
// each push replaces the last one whole, and an unchanged set is dropped.
// Runs on the hub loop.
func (h *hub) broadcastKubeClusters(clusters *fleetgrpc.KubeClusters) {
	if clusters == nil || proto.Equal(h.kubeClusters, clusters) {
		return
	}
	h.kubeClusters = clusters
	for sub := range h.subs {
		sub.enqueueKubeClusters(clusters)
	}
}

// broadcastAutomationStatus caches the scheduler's view of the automation
// agents and fans it out to every subscriber, conflated like the Kubernetes
// connections. Runs on the hub loop.
func (h *hub) broadcastAutomationStatus(st *fleetgrpc.AutomationStatus) {
	if st == nil || proto.Equal(h.automationStatus, st) {
		return
	}
	h.automationStatus = st
	for sub := range h.subs {
		sub.enqueueAutomationStatus(st)
	}
}

// broadcastWorkflowNotifications caches the latest notifications of the
// workflows' notify stages and fans them out to every subscriber, conflated
// like the automation status. Runs on the hub loop.
func (h *hub) broadcastWorkflowNotifications(notes *fleetgrpc.WorkflowNotifications) {
	if notes == nil || proto.Equal(h.workflowNotes, notes) {
		return
	}
	h.workflowNotes = notes
	for sub := range h.subs {
		sub.enqueueWorkflowNotifications(notes)
	}
}

// subscriber is one Watch stream's conflating buffer. pendingState keeps the
// newest State (older ones are dropped — a full snapshot supersedes them);
// pendingRuntime merges by key so a stats-only update and a live-status-only
// update for the same instance both survive. notify is a size-1 signal; the
// per-subscriber pump (watch.go) drains and sends. enqueue NEVER holds mu across
// a network send.
type subscriber struct {
	wantRuntime bool

	mu             sync.Mutex
	pendingState   *fleetgrpc.State
	pendingRuntime map[string]*fleetgrpc.InstanceRuntime
	// pendingBrowserOpen queues control-socket browser.open events in order.
	// Unlike state/runtime these are discrete (each open matters), so they are
	// NOT conflated — they accumulate until drained.
	pendingBrowserOpen []*fleetgrpc.BrowserOpen
	// pendingFileCopy queues control-socket file.copy events in order — discrete
	// like pendingBrowserOpen (each copy request matters).
	pendingFileCopy []*fleetgrpc.FileCopy
	// pendingRemoteMcp is the newest outbound-MCP-tunnel status (conflated like
	// pendingState — only the current status matters).
	pendingRemoteMcp *fleetgrpc.RemoteMcpStatus
	// pendingMicSources is the newest set of attached microphone clients
	// (conflated the same way).
	pendingMicSources    *fleetgrpc.MicSources
	pendingOutputTargets *fleetgrpc.OutputTargets
	pendingActiveJobs    *fleetgrpc.ActiveJobs
	pendingKubeClusters  *fleetgrpc.KubeClusters
	pendingAutomation    *fleetgrpc.AutomationStatus
	pendingNotes         *fleetgrpc.WorkflowNotifications

	notify chan struct{}
}

func newSubscriber(wantRuntime bool) *subscriber {
	return &subscriber{
		wantRuntime:    wantRuntime,
		pendingRuntime: make(map[string]*fleetgrpc.InstanceRuntime),
		notify:         make(chan struct{}, 1),
	}
}

func (s *subscriber) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *subscriber) enqueueState(st *fleetgrpc.State) {
	s.mu.Lock()
	s.pendingState = st
	s.mu.Unlock()
	s.signal()
}

func (s *subscriber) enqueueRuntime(items []*fleetgrpc.InstanceRuntime) {
	s.mu.Lock()
	for _, r := range items {
		s.pendingRuntime[runtimeKey(r.GetFleet(), r.GetInstance())] = r
	}
	s.mu.Unlock()
	s.signal()
}

func (s *subscriber) enqueueBrowserOpen(ev *fleetgrpc.BrowserOpen) {
	s.mu.Lock()
	s.pendingBrowserOpen = append(s.pendingBrowserOpen, ev)
	s.mu.Unlock()
	s.signal()
}

func (s *subscriber) enqueueRemoteMcp(st *fleetgrpc.RemoteMcpStatus) {
	s.mu.Lock()
	s.pendingRemoteMcp = st
	s.mu.Unlock()
	s.signal()
}

func (s *subscriber) enqueueMicSources(sources *fleetgrpc.MicSources) {
	s.mu.Lock()
	s.pendingMicSources = sources
	s.mu.Unlock()
	s.signal()
}

// takeMicSources takes the pending microphone-clients set, if any, out of the
// buffer for sending. Separate from drain only to keep that one's result list
// from growing a sixth positional value.
func (s *subscriber) takeMicSources() *fleetgrpc.MicSources {
	s.mu.Lock()
	defer s.mu.Unlock()
	sources := s.pendingMicSources
	s.pendingMicSources = nil
	return sources
}

func (s *subscriber) enqueueFileCopy(ev *fleetgrpc.FileCopy) {
	s.mu.Lock()
	s.pendingFileCopy = append(s.pendingFileCopy, ev)
	s.mu.Unlock()
	s.signal()
}

func (s *subscriber) enqueueOutputTargets(targets *fleetgrpc.OutputTargets) {
	s.mu.Lock()
	s.pendingOutputTargets = targets
	s.mu.Unlock()
	s.signal()
}
func (s *subscriber) takeOutputTargets() *fleetgrpc.OutputTargets {
	s.mu.Lock()
	defer s.mu.Unlock()
	targets := s.pendingOutputTargets
	s.pendingOutputTargets = nil
	return targets
}

func (s *subscriber) enqueueActiveJobs(jobs *fleetgrpc.ActiveJobs) {
	s.mu.Lock()
	s.pendingActiveJobs = jobs
	s.mu.Unlock()
	s.signal()
}

// takeActiveJobs takes the pending in-flight job set, if any, out of the
// buffer for sending.
func (s *subscriber) takeActiveJobs() *fleetgrpc.ActiveJobs {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := s.pendingActiveJobs
	s.pendingActiveJobs = nil
	return jobs
}

func (s *subscriber) enqueueKubeClusters(clusters *fleetgrpc.KubeClusters) {
	s.mu.Lock()
	s.pendingKubeClusters = clusters
	s.mu.Unlock()
	s.signal()
}

// takeKubeClusters takes the pending Kubernetes connections, if any, out of
// the buffer for sending.
func (s *subscriber) takeKubeClusters() *fleetgrpc.KubeClusters {
	s.mu.Lock()
	defer s.mu.Unlock()
	clusters := s.pendingKubeClusters
	s.pendingKubeClusters = nil
	return clusters
}

func (s *subscriber) enqueueAutomationStatus(st *fleetgrpc.AutomationStatus) {
	s.mu.Lock()
	s.pendingAutomation = st
	s.mu.Unlock()
	s.signal()
}

// takeAutomationStatus takes the pending automation status, if any, out of
// the buffer for sending.
func (s *subscriber) takeAutomationStatus() *fleetgrpc.AutomationStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.pendingAutomation
	s.pendingAutomation = nil
	return st
}

func (s *subscriber) enqueueWorkflowNotifications(notes *fleetgrpc.WorkflowNotifications) {
	s.mu.Lock()
	s.pendingNotes = notes
	s.mu.Unlock()
	s.signal()
}

// takeWorkflowNotifications takes the pending notifications, if any, out of
// the buffer for sending.
func (s *subscriber) takeWorkflowNotifications() *fleetgrpc.WorkflowNotifications {
	s.mu.Lock()
	defer s.mu.Unlock()
	notes := s.pendingNotes
	s.pendingNotes = nil
	return notes
}

// drain takes the pending state + runtime + browser-opens + file-copies +
// remote-MCP status out of the buffer for sending.
func (s *subscriber) drain() (*fleetgrpc.State, []*fleetgrpc.InstanceRuntime, []*fleetgrpc.BrowserOpen, []*fleetgrpc.FileCopy, *fleetgrpc.RemoteMcpStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.pendingState
	s.pendingState = nil
	var rt []*fleetgrpc.InstanceRuntime
	if len(s.pendingRuntime) > 0 {
		rt = make([]*fleetgrpc.InstanceRuntime, 0, len(s.pendingRuntime))
		for _, r := range s.pendingRuntime {
			rt = append(rt, r)
		}
		s.pendingRuntime = make(map[string]*fleetgrpc.InstanceRuntime)
	}
	bo := s.pendingBrowserOpen
	s.pendingBrowserOpen = nil
	fc := s.pendingFileCopy
	s.pendingFileCopy = nil
	rm := s.pendingRemoteMcp
	s.pendingRemoteMcp = nil
	return st, rt, bo, fc, rm
}
