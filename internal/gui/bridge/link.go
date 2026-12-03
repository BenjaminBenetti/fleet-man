package bridge

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
)

// link is the bridge's connection to the daemon the endpoint variables select
// (FLEET_GATEWAY, FLEET_SSH, FLEET_SERVER, else the local one): the Watch
// subscription, and one shared connection for every other RPC.
//
// A switch to another daemon rewrites those variables and calls rebind, which
// bumps the generation. Everything a superseded Watch stream still delivers is
// dropped by generation, so the old daemon's state never repaints the new
// one's.
type link struct {
	b *Bridge

	mu     sync.Mutex
	conn   *fleetclient.Conn
	gen    int
	cancel context.CancelFunc
	// notified is the generation the FleetTUIConnected nudge was sent for.
	notified int
	parent   context.Context
	stopAll  context.CancelFunc
	state    *fleetgrpc.State // the latest pushed snapshot
	pushes   uint64           // how many snapshots were pushed
	up       bool             // the Watch stream is open
	retry    context.CancelFunc
}

const (
	reconnectInitial = 250 * time.Millisecond
	reconnectMax     = 5 * time.Second
	mutationTimeout  = 5 * time.Second
)

func newLink(b *Bridge) *link {
	ctx, cancel := context.WithCancel(context.Background())
	return &link{b: b, parent: ctx, stopAll: cancel, notified: -1}
}

func (l *link) start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spawnLocked()
}

func (l *link) stop() {
	l.stopAll()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
}

func (l *link) spawnLocked() {
	ctx, cancel := context.WithCancel(l.parent)
	l.cancel = cancel
	go l.watch(ctx, l.gen)
}

// rebind drops the current daemon and connects to the one the endpoint
// variables now select.
func (l *link) rebind() {
	l.mu.Lock()
	if l.cancel != nil {
		l.cancel()
	}
	l.gen++
	l.up = false
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
	l.state = nil
	l.b.Forget(daemonPushes...)
	l.spawnLocked()
	l.mu.Unlock()
}

// reconnect retries a Watch stream that is down at once (the user pressed
// Retry).
func (l *link) reconnect() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retry != nil && !l.up {
		l.retry()
	}
}

func (l *link) setUp(gen int, up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen == l.gen {
		l.up = up
	}
}

// dropBroken lets go of a shared connection whose transport is down: its
// target may be gone for good (an SSH tunnel's port changes).
func (l *link) dropBroken() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil {
		return
	}
	if c, ok := l.conn.Invoker().(interface{ GetState() connectivity.State }); ok && c.GetState() != connectivity.Ready {
		_ = l.conn.Close()
		l.conn = nil
	}
}

func (l *link) generation() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gen
}

// dial is the shared connection, dialled on first use. The dial itself runs
// without the lock: it can take seconds (a spawn, a remote).
func (l *link) dial(ctx context.Context) (*fleetclient.Conn, error) {
	l.mu.Lock()
	if l.conn != nil {
		c := l.conn
		l.mu.Unlock()
		return c, nil
	}
	gen := l.gen
	l.mu.Unlock()

	c, err := fleetclient.Dial(ctx)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gen != gen {
		_ = c.Close()
		return nil, errors.New("switched to another fleet")
	}
	if l.conn != nil {
		_ = c.Close()
		return l.conn, nil
	}
	l.conn = c
	return c, nil
}

// service is the daemon's client.
func (l *link) service(ctx context.Context) (fleetgrpc.FleetServiceClient, error) {
	c, err := l.dial(ctx)
	if err != nil {
		return nil, err
	}
	return c.Service(), nil
}

// call runs one bounded RPC.
func (l *link) call(ctx context.Context, timeout time.Duration, fn func(context.Context, fleetgrpc.FleetServiceClient) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	svc, err := l.service(ctx)
	if err != nil {
		return err
	}
	return fn(ctx, svc)
}

// local runs one bounded RPC against the LOCAL daemon, whatever daemon the GUI
// is on (the armada registry, the theme).
func (l *link) local(ctx context.Context, timeout time.Duration, fn func(context.Context, fleetgrpc.FleetServiceClient) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := fleetclient.DialLocal(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(ctx, c.Service())
}

// lastState is the latest pushed snapshot (nil before the first).
func (l *link) lastState() *fleetgrpc.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// pushCount tells a later noteState whether a snapshot was pushed meanwhile.
func (l *link) pushCount() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pushes
}

// noteState shows the state a mutation's reply carried, ahead of the push the
// mutation caused. since is pushCount before the call: a push that arrived
// after it may be newer than the reply.
func (l *link) noteState(st *fleetgrpc.State, since uint64) {
	if st == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pushes != since {
		return
	}
	l.state = st
	l.b.Retain("stateChanged", &fleetgrpc.StateChanged{State: st})
}

// daemonPushes are the retained pushes that belong to one daemon.
var daemonPushes = []string{
	"stateChanged", "runtimeSnapshot", "remoteMcpStatus", "micSources", "outputTargets",
	"kubeClusters", "activeJobs", "automationStatus", "workflowNotifications",
}

// connStatus is the renderer's view of the link.
type connStatus struct {
	State         string     `json:"state"` // connecting | connected | error
	Gen           int        `json:"gen"`
	ServerVersion string     `json:"serverVersion,omitempty"`
	Error         *WireError `json:"error,omitempty"`
	Remote        bool       `json:"remote"`
	Gateway       bool       `json:"gateway"`
	SSH           bool       `json:"ssh"`
	Endpoint      endpoint   `json:"endpoint"`
}

func (l *link) status(gen int, state, version string, err error) {
	if gen != l.generation() {
		return
	}
	st := connStatus{
		State: state, Gen: gen, ServerVersion: version,
		Remote: fleetclient.IsRemote(), Gateway: fleetclient.IsGateway(), SSH: fleetclient.IsSSH(),
		Endpoint: currentEndpoint(),
	}
	if err != nil {
		st.Error = toWireError(err)
	}
	l.b.Retain("conn", st)
}

// watch keeps one Watch subscription for the GUI's lifetime, reconnecting with
// backoff (a daemon upgrade, a dropped remote).
func (l *link) watch(ctx context.Context, gen int) {
	backoff := reconnectInitial
	l.status(gen, "connecting", "", nil)
	for ctx.Err() == nil {
		attempt, cancel := context.WithCancel(ctx)
		l.mu.Lock()
		if gen == l.gen {
			l.retry = cancel
		}
		l.mu.Unlock()
		opened, err := l.watchOnce(attempt, gen)
		l.setUp(gen, false)
		if ctx.Err() != nil {
			cancel()
			return
		}
		if attempt.Err() != nil { // Retry, during the attempt
			cancel()
			backoff = reconnectInitial
			l.status(gen, "connecting", "", nil)
			continue
		}
		l.status(gen, "error", "", err)
		if opened {
			backoff = reconnectInitial
		} else {
			backoff = min(backoff*2, reconnectMax)
			if key := fleetclient.UnknownSSHHostKey(err); key != nil {
				l.b.svc.hostKeys.offerConnect(gen, err)
			}
		}
		select {
		case <-ctx.Done():
			cancel()
			return
		case <-attempt.Done(): // Retry
			backoff = reconnectInitial
			l.status(gen, "connecting", "", nil)
		case <-time.After(backoff):
		}
		cancel()
	}
}

func (l *link) watchOnce(ctx context.Context, gen int) (opened bool, err error) {
	conn, err := fleetclient.Dial(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	stopPrompts, _ := fleetclient.StartGitHostKeyPrompts(ctx, conn.Service(), l.b.svc.hostKeys.gitPrompt(gen))
	defer stopPrompts()

	stream, err := conn.Service().Watch(ctx, &fleetgrpc.WatchRequest{
		IncludeInitialState: true,
		SubscribeRuntime:    true,
	}, grpc.WaitForReady(true))
	if err != nil {
		return false, err
	}
	l.dropBroken()
	l.setUp(gen, true)
	l.status(gen, "connected", conn.ServerVersion(), nil)
	l.b.svc.connected(gen)
	l.nudge(gen)

	runtime := map[string]*fleetgrpc.InstanceRuntime{}
	for {
		ev, err := stream.Recv()
		if err != nil {
			return true, err
		}
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		l.deliver(gen, ev, runtime)
	}
}

// nudge fires the daemon's once-per-open reconcile hook, once per connection.
func (l *link) nudge(gen int) {
	l.mu.Lock()
	already := l.notified == gen
	l.notified = gen
	l.mu.Unlock()
	if already {
		return
	}
	go func() {
		_ = l.call(l.parent, mutationTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
			_, err := svc.FleetTUIConnected(ctx, &fleetgrpc.FleetTUIConnectedRequest{})
			return err
		})
	}()
}

func (l *link) deliver(gen int, ev *fleetgrpc.Event, runtime map[string]*fleetgrpc.InstanceRuntime) {
	if gen != l.generation() {
		return
	}
	b := l.b
	switch k := ev.GetKind().(type) {
	case *fleetgrpc.Event_StateChanged:
		l.mu.Lock()
		l.state = k.StateChanged.GetState()
		l.pushes++
		b.Retain("stateChanged", k.StateChanged)
		l.mu.Unlock()
	case *fleetgrpc.Event_RuntimeChanged:
		for _, r := range k.RuntimeChanged.GetRuntime() {
			runtime[r.GetFleet()+"/"+r.GetInstance()] = r
		}
		// Renderers get the delta; a late one gets the merged set.
		all := &fleetgrpc.RuntimeChanged{}
		for _, r := range runtime {
			all.Runtime = append(all.Runtime, r)
		}
		b.mu.Lock()
		if _, ok := b.retained["runtimeSnapshot"]; !ok {
			b.order = append(b.order, "runtimeSnapshot")
		}
		b.retained["runtimeSnapshot"] = all
		b.broadcastLocked("runtimeChanged", k.RuntimeChanged)
		b.mu.Unlock()
	case *fleetgrpc.Event_RemoteMcpStatus:
		b.Retain("remoteMcpStatus", k.RemoteMcpStatus)
	case *fleetgrpc.Event_MicSources:
		b.Retain("micSources", k.MicSources)
		b.svc.micSettings(k.MicSources.GetSettings())
	case *fleetgrpc.Event_OutputTargets:
		if b.svc.outputSettings(k.OutputTargets) {
			b.Retain("outputTargets", k.OutputTargets)
		}
	case *fleetgrpc.Event_KubeClusters:
		b.Retain("kubeClusters", k.KubeClusters)
	case *fleetgrpc.Event_ActiveJobs:
		b.Retain("activeJobs", k.ActiveJobs)
	case *fleetgrpc.Event_AutomationStatus:
		b.Retain("automationStatus", k.AutomationStatus)
	case *fleetgrpc.Event_WorkflowNotifications:
		b.Retain("workflowNotifications", k.WorkflowNotifications)
	case *fleetgrpc.Event_BrowserOpen:
		b.svc.browserOpen(k.BrowserOpen)
	case *fleetgrpc.Event_FileCopy:
		b.svc.copies.request(k.FileCopy)
	}
}
