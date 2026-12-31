package appview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

func workspaceDir() string {
	dir, _ := os.Getwd()
	return dir
}

// WatchSiblings uses the same observation loop on the daemon host, limited
// to the Compose project of a devcontainer. No host commands, process scans,
// workspace scans or Kubernetes clients are started here.
func WatchSiblings(ctx context.Context, cfg Config, history []byte, commands <-chan Command, send func(Event) error) error {
	cfg.Host = true
	return observe(ctx, cfg, history, nil, commands, send)
}

type workspace struct {
	files    []*fleetgrpc.AppComposeFile
	canStart bool
}

func watchWorkspace(ctx context.Context, cfg Config, project <-chan struct{}, publish func(workspace)) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		ws := workspace{files: findCompose(ctx, cfg.Workspace)}
		// Only a file or a known project can offer a Compose action.
		// Avoid starting a Docker CLI every 30s on other instances.
		if cfg.Socket == "" && (len(ws.files) > 0 || project == nil) {
			probe, cancel := context.WithTimeout(ctx, 3*time.Second)
			ws.canStart = composeCommand(probe, cfg.Workspace, "", "version").Run() == nil
			cancel()
			for _, file := range ws.files {
				file.CanStart = ws.canStart
			}
		}
		publish(ws)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-project:
			// Compose -f can point outside the workspace or use any
			// filename. Probe immediately on the first such project.
			project = nil
		}
	}
}

func publisher[T any](ctx context.Context, ch chan<- T) func(T) {
	return func(v T) {
		select {
		case ch <- v:
		case <-ctx.Done():
		}
	}
}

func observe(parent context.Context, cfg Config, saved []byte, contexts []string, commands <-chan Command, send func(Event) error) error {
	if !cfg.Host && cfg.Socket == "" {
		cfg.podman = &podmanService{}
		defer cfg.podman.close()
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	var history History
	if len(saved) > 0 && json.Unmarshal(saved, &history) != nil {
		history = History{}
	}
	engine := make(chan engineUpdate)
	processes := make(chan part)
	clusters := make(chan part)
	files := make(chan workspace)
	project := make(chan struct{})
	var projectOnce sync.Once
	kubeChanges := make(chan kubeInput, 1)
	capture := newCaptureWatch(ctx, &wg)
	if !cfg.Host {
		cfg.guard = &capture.guard
	}
	var routes []Route
	cfg.ContainerID = dockerSelfID(cfg)
	wg.Go(func() { watchDocker(ctx, cfg, 3*time.Second, publisher(ctx, engine)) })
	if !cfg.Host {
		// Never discover or invoke credential plugins as a different user.
		if cfg.Socket == "" {
			previous := history.Clusters
			wg.Go(func() { watchKube(ctx, previous, kubeChanges, publisher(ctx, clusters)) })
		}
		wg.Go(func() { watchProcesses(ctx, publisher(ctx, processes)) })
		wg.Go(func() { watchWorkspace(ctx, cfg, project, publisher(ctx, files)) })
	}

	var docker engineUpdate
	var kube, native part
	var ws workspace
	var input *kubeInput
	var last *View
	var targets map[string]target
	requests := newRequests(ctx, &wg)
	for {
		select {
		case <-ctx.Done():
			return nil
		case update := <-engine:
			if cfg.Host && update.Engine == "" {
				return nil
			}
			docker = update
			if !cfg.Host {
				capture.update(cfg.Collect, docker)
			}
		case progress := <-capture.progress:
			capture.changed(progress, docker)
		case sample := <-capture.samples:
			capture.sampled(sample)
		case line := <-capture.console.lines:
			if err := send(capture.console.batch(line)); err != nil {
				return err
			}
			continue
		case record := <-capture.queue.Records:
			capture.queue.Done(record)
			if cfg.Collect {
				if !capture.valid(record) {
					// The sender disappeared or its address changed while
					// this record was queued. Report the gap, never guess.
					record = tap.Record{Missed: true}
				}
				record.Missed = record.Missed || capture.queue.Lost()
				if err := send(Event{Export: &record}); err != nil {
					return err
				}
			}
			continue
		case ws = <-files:
		case native = <-processes:
		case kube = <-clusters:
			history.Clusters = kube.Memory
		case cmd := <-commands:
			switch cmd.Op {
			case "ping":
				if err := send(Event{Pong: true}); err != nil {
					return err
				}
				continue
			case "contexts":
				contexts = cmd.Contexts
				if !cfg.Host && cfg.Collect != cmd.Collect {
					cfg.Collect = cmd.Collect
					capture.update(cfg.Collect, docker)
				}
			case "cancel":
				req := requests.active[cmd.ID]
				requests.stop(cmd.ID)
				if req == nil || req.ready == nil {
					continue
				}
			case "action", "logs", "forward":
				if cmd.Action == "forget" && cmd.Op == "action" && last.Allows("forget", cmd.Target) && history.forget(cmd.Target) {
					if err := send(Event{ID: cmd.ID, Done: true}); err != nil {
						return err
					}
					break
				}
				if err := requests.begin(cmd, last, targets, send); err != nil {
					return err
				}
				if cmd.Action != "start-cluster" {
					continue
				}
			default:
				return errors.New("invalid application command")
			}
		case response := <-requests.results:
			if err := requests.forward(response, send); err != nil {
				return err
			}
			if response.owner.ready == nil {
				continue
			}
		}

		// Do not report an empty engine (or discard cluster history) while
		// we are still waiting for the first Docker response.
		if docker.Engine == "" {
			continue
		}
		available := docker.Engine == "own" || docker.Engine == "shared"
		if !cfg.Host && cfg.Socket == "" {
			in := kubeInput{Nodes: docker.Clusters, UnknownNodes: !available, Contexts: contexts, EngineID: docker.ID}
			if docker.Engine == "shared" {
				in.SelfID, in.Workspace, in.Checkout = cfg.ContainerID, cfg.Workspace, cfg.Checkout
			}
			if input == nil || !reflect.DeepEqual(*input, in) {
				input = &in
				select {
				case <-kubeChanges:
				default:
				}
				kubeChanges <- in
			}
		}
		now := time.Now()
		d := history.dockerPart(cfg, docker, ws.canStart && available, now)
		if len(history.Projects) > 0 {
			projectOnce.Do(func() { close(project) })
		}
		v := NewView(nil)
		v.include(d)
		v.include(kube)
		v.include(native)
		v.stateTimes(last, now.UnixMilli())
		targets = d.Targets
		maps.Copy(targets, kube.Targets)
		v.offerCorrections(targets)
		var discovered []*fleetgrpc.AppComposeFile
		if available && !docker.ambiguous {
			discovered = ws.files
		}
		v.setSources(d, kube, discovered)
		if !cfg.Host {
			capture.apply(v, docker)
		}
		if !cfg.Host && cfg.Collect {
			if !reflect.DeepEqual(routes, capture.plan.routes) {
				routes = capture.plan.routes
				if err := send(Event{Routes: routes}); err != nil {
					return err
				}
			}
		} else {
			routes = nil
		}
		requests.clusterProgress(v, docker.Clusters)
		for _, file := range v.Sources.Files {
			if file.CanStart {
				path := filepath.Join(cfg.Workspace, file.Path)
				targets[fileTarget(file.Path)] = docker.composeStart(cfg.Workspace, filepath.Dir(path), "", []string{path}, "")
			}
		}

		// Send durable state before its corresponding map. A daemon restart
		// immediately after a visible update then restores the same project.
		data, err := json.Marshal(history)
		if err == nil && len(data) <= MaxHistory && !bytes.Equal(saved, data) {
			saved = data
			if err := send(Event{History: data}); err != nil {
				return err
			}
		}
		for _, frame := range v.Frames(last) {
			if err := send(Event{Frame: frame}); err != nil {
				return err
			}
		}
		last = v
		if err := requests.reconcile(v, targets, send); err != nil {
			return err
		}
	}
}

// File paths and node ids occupy separate namespaces.
func fileTarget(path string) string { return "\x00file/" + path }

type request struct {
	cmd      Command
	cancel   context.CancelFunc
	key      string
	lastTime int64
	ready    chan struct{} // local cluster start waits for the read-only watch
}

type response struct {
	owner *request
	event Event
}

type requests struct {
	ctx     context.Context
	wg      *sync.WaitGroup
	active  map[uint64]*request
	results chan response
}

func newRequests(ctx context.Context, wg *sync.WaitGroup) *requests {
	return &requests{ctx: ctx, wg: wg, active: make(map[uint64]*request), results: make(chan response, 8)}
}

func (r *requests) stop(id uint64) {
	if req := r.active[id]; req != nil {
		req.cancel()
		delete(r.active, id)
	}
}

func (r *requests) begin(c Command, v *View, targets map[string]target, send func(Event) error) error {
	id := c.Target
	if c.Op == "action" && c.Action == "start-file" {
		id = fileTarget(id)
	} else if c.Op == "action" && c.Action == "start-cluster" {
		id = clusterTarget(id)
	}
	t := targets[id]
	allowed := v.AllowsCommand(c)
	if c.Op == "forward" && c.Peer != "" && c.Target == "" {
		t, allowed = siblingPort(c.Peer), true
	}
	if !allowed || c.Op == "logs" && t.Logs == nil || c.Op == "action" && t.Action == nil || c.Op == "forward" && t.Forward == nil {
		return send(Event{ID: c.ID, Done: true, Error: "This action is not available."})
	}
	if len(r.active) >= MaxRequests || c.Op != "action" && len(r.active) >= MaxLogStreams || r.active[c.ID] != nil {
		return send(Event{ID: c.ID, Done: true, Error: "Too many application requests."})
	}
	r.start(c, t, 0)
	return nil
}

func (r *requests) start(c Command, t target, after int64) {
	ctx, cancel := context.WithCancel(r.ctx)
	req := &request{cmd: c, cancel: cancel, key: t.Key, lastTime: after}
	if c.Op == "action" && c.Action == "start-cluster" {
		req.ready = make(chan struct{}, 1)
	}
	r.active[c.ID] = req
	r.wg.Go(func() {
		defer cancel()
		reply := func(e Event) {
			e.ID = c.ID
			select {
			case r.results <- response{req, e}:
			case <-ctx.Done():
			}
		}
		var err error
		if c.Op == "logs" {
			err = streamLogs(ctx, t, c, after, reply)
		} else if c.Op == "forward" {
			err = t.Forward(ctx, c.Port, func(port uint32) {
				reply(Event{Forward: &fleetgrpc.ApplicationForwardReply{Port: port}})
			})
		} else if req.ready != nil {
			boot, stop := context.WithTimeout(ctx, 4*time.Minute)
			defer stop()
			err = t.Action(boot, c.Action)
			if err == nil {
				select {
				case <-req.ready:
				case <-boot.Done():
					err = errors.New("the cluster did not become ready, check its status in the instance")
				}
			}
		} else {
			err = t.Action(ctx, c.Action)
		}
		end := Event{Done: true}
		if err != nil {
			end.Error = display(err.Error())
		}
		reply(end)
	})
}

func (r *requests) forward(res response, send func(Event) error) error {
	e := res.event
	req := r.active[e.ID]
	if req != res.owner {
		return nil
	}
	if e.Logs != nil {
		for _, line := range e.Logs.Lines {
			req.lastTime = max(req.lastTime, line.Time)
		}
	}
	if e.Done {
		// A Docker log follow ends at die. Keep the subscription and wait
		// for a new generation rather than reconnecting to a dead container.
		if req.cmd.Op == "logs" && req.cmd.Follow && e.Error == "" {
			return nil
		}
		r.stop(e.ID)
	}
	return send(e)
}

func (r *requests) reconcile(v *View, targets map[string]target, send func(Event) error) error {
	for id, req := range r.active {
		c := req.cmd
		if c.Peer != "" || c.Op != "forward" && (c.Op != "logs" || !c.Follow) {
			continue
		}
		next := targets[c.Target]
		if !v.AllowsCommand(c) || c.Op == "logs" && next.Logs == nil || c.Op == "forward" && (next.Forward == nil || next.Key != req.key) {
			r.stop(id)
			if err := send(Event{ID: id, Done: true}); err != nil {
				return err
			}
		} else if next.Key != req.key {
			r.stop(id)
			r.start(c, next, req.lastTime)
		}
	}
	return nil
}

func streamLogs(ctx context.Context, t target, cmd Command, after int64, reply func(Event)) error {
	tail := min(cmd.Tail, 3000)
	if tail == 0 {
		tail = 200
	}
	lines := make(chan *fleetgrpc.AppLogLine, 64)
	done := make(chan error, 1)
	go func() {
		done <- t.Logs(ctx, tail, cmd.Follow, publisher(ctx, lines))
		close(lines)
	}()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	var batch []*fleetgrpc.AppLogLine
	size := 0
	flush := func() {
		if len(batch) != 0 {
			reply(Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: batch}})
			batch, size = nil, 0
		}
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				flush()
				return <-done
			}
			if after != 0 && line.Time <= after {
				continue
			}
			line.Node = cmd.Target
			n := encodedSize(line)
			if size+n > frameBudget {
				flush()
			}
			size += n
			batch = append(batch, line)
		case <-tick.C:
			flush()
		}
	}
}
