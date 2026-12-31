package server

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// A request belongs to a single connection. Its cancellation or completion
// must never be delivered to a replacement helper.
type applicationSource struct {
	w             *applicationWatch
	host          bool
	ctx           context.Context
	cancel        context.CancelFunc
	commands      chan appview.Command
	seq           uint64
	calls         map[uint64]*applicationCall
	view, pending *appview.View
	routes        *appview.Routes
}

func (w *applicationWatch) source(host bool) *applicationSource {
	ctx, cancel := context.WithCancel(w.ctx)
	return &applicationSource{
		w: w, ctx: ctx, cancel: cancel, host: host,
		commands: make(chan appview.Command, 2*appview.MaxRequests), calls: make(map[uint64]*applicationCall),
	}
}

func (s *applicationSource) accept(e appview.Event) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	// JSON permits null elements in repeated messages. Reject the
	// update before these reach the shared map or a viewer.
	f := e.Frame
	if slices.Contains(f.GetNodes(), nil) || slices.Contains(f.GetGroups(), nil) ||
		slices.Contains(f.GetEdges(), nil) || slices.Contains(f.GetSources().GetFiles(), nil) ||
		slices.Contains(f.GetSources().GetClusters(), nil) || slices.Contains(e.Logs.GetLines(), nil) {
		return errors.New("invalid application message")
	}
	if e.ID != 0 {
		s.deliver(e)
		return nil
	}
	if e.Logs != nil {
		s.console(e.Logs)
		return nil
	}
	if e.Export != nil {
		s.ingest(e.Export)
		return nil
	}
	if e.Routes != nil {
		s.routes = appview.NewRoutes(e.Routes)
	}
	if len(e.History) != 0 {
		s.save(e.History)
	}
	if f == nil {
		return nil
	}
	if s.pending == nil {
		if f.Snapshot {
			s.pending = appview.NewView(nil)
		} else if s.view != nil {
			s.pending = s.view.Clone()
		} else {
			return errors.New("missing application snapshot")
		}
	}
	s.pending.Apply(f)
	if f.More {
		return nil
	}
	if s.pending.Sources.GetHelper() != "ready" {
		return errors.New("missing application sources")
	}
	w := s.w
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	s.view, s.pending = s.pending, nil
	if s.host {
		w.host, w.siblings = s, siblingView(s.view)
	} else {
		w.helper, w.main = s, s.view
	}
	w.publishLocked()
	return nil
}

func (w *applicationWatch) run() {
	w.loadCorrections()
	var sibling sync.WaitGroup
	sibling.Go(w.refreshTelemetry)
	if w.inst.Backend == "" || w.inst.Backend == fleet.BackendDevcontainer {
		sibling.Go(func() {
			s := w.source(true)
			defer s.cancel()
			cfg := appview.Config{ContainerID: w.inst.ContainerID, Workspace: w.inst.WorkspaceDir, ForwardSibling: w.forwardSibling}
			_ = w.hub.siblings(s.ctx, cfg, s.load(), s.commands, s.accept)
			w.hub.mu.Lock()
			defer w.hub.mu.Unlock()
			if w.host != nil {
				w.host, w.siblings = nil, nil
				w.publishLocked()
			}
		})
	}
	w.supervise()
	sibling.Wait()
}

// Start the staged helper without a version probe on each open. An
// incompatible or missing ready message gets one repair before backing off.
// Once running, a lost exec gets a fresh snapshot from a new helper.
func (w *applicationWatch) supervise() {
	var launch applicationLaunch
	var repairAfter time.Time
	var triedRoot bool
	delay := w.hub.retry
	for w.ctx.Err() == nil {
		s := w.source(false)
		result := s.serve(launch, !triedRoot)
		s.cancel()
		if w.ctx.Err() != nil {
			return
		}
		switch {
		case result.denied != "":
			triedRoot = true
			launch.socket = result.denied
			continue
		case launch.socket != "" && !result.ready:
			// The backend could not elevate. Keep the original user and
			// report permission denied along with that user's other sources.
			launch.socket = ""
			continue
		case result.ready:
			if launch.socket != "" {
				// Recheck the session user's access on each new connection.
				launch = applicationLaunch{}
			}
			triedRoot = false
			delay, repairAfter = w.hub.retry, time.Time{}
			w.missedTelemetry()
			w.progress("failed", "The application helper stopped. Reconnecting…")
		case !time.Now().Before(repairAfter):
			w.progress("starting", "Installing the application helper…")
			home, err := w.hub.stage(w.ctx, w.inst)
			// A lost connection can interrupt installation too. Retry
			// after backoff without copying a binary on every failed exec.
			repairAfter = time.Now().Add(30 * time.Second)
			if err == nil {
				launch.home, launch.staged = home, true
				continue
			}
			fallthrough
		default:
			w.progress("failed", "Fleet could not start the application helper. Check that the instance is running, reachable and has free space. Retrying…")
		}
		select {
		case <-w.ctx.Done():
			return
		case <-time.After(delay):
			delay = min(30*time.Second, delay*2)
		}
	}
}

type applicationExit struct {
	ready  bool
	denied string
}

// A home install and its reports are controlled by the session user.
// Never turn an arbitrary path or a rootless user's Docker context into
// a privileged connection. These are the system and pod engine sockets.
func retryApplicationSocket(socket, user string) bool {
	if user == "root" || user == "0" {
		return false
	}
	switch socket {
	case "/run/docker.sock", "/var/run/docker.sock", "/var/run/docker-host.sock",
		"/run/podman/podman.sock", "/opt/fleet/docker/docker.sock":
		return true
	}
	return false
}

func (s *applicationSource) serve(launch applicationLaunch, tryRoot bool) (out applicationExit) {
	w := s.w
	if launch.socket == "" && (w.inst.Backend == "" || w.inst.Backend == fleet.BackendDevcontainer) {
		w.hub.mu.Lock()
		if w.mode.collecting() && len(w.viewers) == 0 {
			launch.fleet = w.key.fleet
		}
		w.hub.mu.Unlock()
	}
	conn, err := w.hub.open(s.ctx, w.inst, launch)
	if err != nil {
		return out
	}
	var wg sync.WaitGroup
	defer func() { s.cancel(); wg.Wait() }()
	wg.Go(func() { <-s.ctx.Done(); _ = conn.Close() })
	timeout := time.AfterFunc(appview.Lease, s.cancel)
	defer timeout.Stop()
	counter := tap.NewCounter(conn)
	reader := appview.NewReader(counter)
	var hello appview.Event
	if reader.Read(&hello) != nil || hello.Ready != appview.Protocol || hello.Build != appview.HelperBuild() {
		return out
	}
	cfg := appview.Config{
		ContainerID: s.w.inst.ContainerID, Private: s.w.inst.Backend == fleet.BackendKubernetes,
		Socket: launch.socket,
	}
	if launch.socket != "" && !cfg.Private {
		cfg.Workspace = appview.WorkspaceMount(s.ctx, cfg.ContainerID, s.w.inst.WorkspaceDir)
	}
	if s.w.inst.Backend == "" || s.w.inst.Backend == fleet.BackendDevcontainer {
		cfg.Checkout = appview.CheckoutAt(s.w.inst.WorkspaceDir)
	}
	contexts, collect := s.w.settings()
	cfg.Collect = collect
	open := appview.Command{Op: "open", Config: &cfg, History: s.load(), Contexts: contexts}
	wg.Go(func() { s.write(conn, open, counter.Acks) })
	timeout.Reset(appview.Lease + 5*time.Second)
	for s.ctx.Err() == nil {
		var e appview.Event
		if reader.Read(&e) != nil {
			break
		}
		if e.Pong {
			timeout.Reset(appview.Lease + 5*time.Second)
			continue
		}
		if src := e.Frame.GetSources(); tryRoot && src.GetEngine() == "denied" && retryApplicationSocket(src.Socket, src.User) {
			out.denied = src.Socket
			break
		}
		if src := e.Frame.GetSources(); launch.socket != "" && src != nil && src.Engine != "own" && src.Engine != "shared" {
			// Do not replace useful permission diagnostics with root's identity.
			out.ready = false
			break
		}
		if s.accept(e) != nil {
			break
		}
		out.ready = s.view != nil
	}
	return out
}

func (s *applicationSource) write(conn io.Writer, cmd appview.Command, acks <-chan uint64) {
	defer s.cancel()
	ping := time.NewTicker(appview.Lease / 3)
	defer ping.Stop()
	for s.ctx.Err() == nil && appview.Write(conn, cmd) == nil {
		select {
		case <-s.ctx.Done():
			return
		case <-ping.C:
			cmd = appview.Command{Op: "ping"}
		case ack := <-acks:
			cmd = appview.Command{Op: "ack", Ack: ack}
		case <-s.w.changed:
			contexts, collect := s.w.settings()
			cmd = appview.Command{Op: "contexts", Contexts: contexts, Collect: collect}
		case cmd = <-s.commands:
		}
	}
}
