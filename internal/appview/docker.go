package appview

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
)

var errDockerEvents = errors.New("Docker events disconnected")
var errDockerScope = errors.New("Fleet could not tell which containers belong to this instance. Use a local engine or allow the engine to inspect the instance container.")

const dockerSamplePeriod = 4 * time.Second

// Each connection starts from scratch. Docker's event replay buffer is
// small and can be exhausted just by a few containers' health checks.
func watchDocker(ctx context.Context, config Config, retry time.Duration, publish func(engineUpdate)) {
	scope := dockerScope{host: config.Host, workspace: config.Workspace, recorded: config.Checkout, localPorts: !config.Host, forwardSibling: config.ForwardSibling}
	if !config.Private {
		scope.self = config.ContainerID
	}
	for ctx.Err() == nil {
		socket := config.Socket
		var selected, service bool
		if socket == "" {
			socket, selected, scope.shellSocket = dockerEndpoint()
			if socket == "" && !selected && !scope.shared && config.podman != nil {
				if cli, err := exec.LookPath("podman"); err == nil {
					service = true
					socket = config.podman.open(ctx, cli)
				}
			}
		}
		if config.Host && scope.self == "" {
			publish(engineUpdate{})
			return
		}
		err := os.ErrNotExist
		if filepath.IsAbs(socket) {
			api := newDockerAPI(socket)
			err = api.watch(ctx, config, &scope, publish)
			api.client.CloseIdleConnections()
			if err == nil || ctx.Err() != nil {
				return
			}
		}
		if !errors.Is(err, errDockerEvents) {
			update := engineUpdate{Engine: "none"}
			switch {
			case config.Host:
				// An empty Engine ends the sibling watch. Clear stale
				// targets and retry while the host engine is unavailable.
			case errors.Is(err, os.ErrPermission), errors.Is(err, errDockerDenied):
				update.Engine = "denied"
				if errors.Is(err, os.ErrPermission) {
					update.Socket = plainText(socket)
				} else {
					update.Detail = "The container engine denied the request. Check its access policy for this user."
				}
				update.User = strconv.Itoa(os.Getuid())
				if u, err := user.Current(); err == nil {
					update.User = plainText(u.Username)
				}
			case errors.Is(err, errDockerScope):
				update.Detail = errDockerScope.Error()
			case service:
				update.Detail = "Fleet could not start Podman's local API. Check that podman info works in this instance."
			case socket != "":
				update.Detail = "The container engine is not responding. Check that docker info or podman info works in this instance."
			case selected:
				update.Detail = "Choose a local Docker or Podman socket in this instance."
			}
			publish(update)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

type dockerEntry struct {
	container
	cpu      dockerCPU
	reserved []networkName
	links    map[string]dockerNetwork
}

func sameEndpoints(a, b map[string]dockerNetwork) bool {
	return maps.EqualFunc(a, b, func(x, y dockerNetwork) bool {
		return x.NetworkID == y.NetworkID && x.IPAddress == y.IPAddress && x.GlobalIPv6Address == y.GlobalIPv6Address
	})
}

// A stopped container has no DNS entry, but Docker can restore its
// aliases at any moment, including for one-offs omitted from the map.
type networkName struct{ network, host string }

func (i *dockerInspect) reservedNames() []networkName {
	var names []networkName
	for network, n := range i.NetworkSettings.Networks {
		remember := func(host string) {
			if host != "" {
				names = append(names, networkName{network, strings.ToLower(host)})
			}
		}
		remember(strings.TrimPrefix(i.Name, "/"))
		remember(i.Config.Labels[dockerComposeLabel+"service"])
		for _, host := range n.Aliases {
			remember(host)
		}
		for _, host := range n.DNSNames {
			remember(host)
		}
	}
	return names
}

func (u *engineUpdate) exclude(c dockerSummary) {
	if c.State != "running" {
		// Docker list omits aliases. Do not inspect a hidden container
		// to find out which names it could claim on restart.
		for network := range c.NetworkSettings.Networks {
			u.reserved[networkName{network, ""}] = true
		}
	}
}

type dockerView struct {
	guard   *withdrawalGuard
	api     *dockerAPI
	scope   dockerScope
	update  engineUpdate
	exits   map[string]dockerExit
	entries map[string]*dockerEntry
}

func (d *dockerAPI) watch(ctx context.Context, cfg Config, scope *dockerScope, publish func(engineUpdate)) error {
	if err := d.ping(ctx); err != nil {
		return err
	}
	// A host-side view does no further work on a non-Compose instance.
	if self := scope.self; self != "" {
		var me dockerInspect
		err := d.get(ctx, "/containers/"+self+"/json", &me)
		switch {
		case err == nil:
			if !dockerID.MatchString(me.ID) || !strings.HasPrefix(me.ID, self) {
				return errors.New("unexpected Docker container id")
			}
			scope.setSelf(&me)
		case scope.shared || !errors.Is(err, os.ErrNotExist):
			// Once identified as shared, a missing instance after a
			// reconnect is never evidence of a private engine.
			return err
		}
	}
	v := dockerView{api: d, guard: cfg.guard, scope: *scope, exits: make(map[string]dockerExit)}
	// A lost event stream doesn't resolve a disputed checkout. Carry
	// the last listing's evidence into the first list after reconnect.
	defer func() { scope.projects = v.scope.projects }()
	if cfg.Host && v.scope.project == "" {
		publish(engineUpdate{})
		return nil
	}
	if cfg.Host && v.scope.missingProjectDir() {
		// No safe host filter. Do not list or subscribe by name alone.
		publish(engineUpdate{Engine: "shared", Detail: missingComposeDir, ambiguous: true})
		return nil
	}
	sidecar := false
	if cfg.Private && !v.scope.shared {
		path, err := filepath.EvalSymlinks(d.socket)
		sidecar = err == nil && path == "/opt/fleet/docker/docker.sock"
	}
	if !v.scope.shared && !sidecar {
		// A VM may have no container id, and a filtered host socket
		// can return 404 for it. Only a direct local peer establishes
		// a private engine, including on subsequent connections.
		d.localOnly.Store(true)
		if !d.local.Load() {
			return errDockerScope
		}
	}
	if !cfg.Host && cfg.Socket == "" {
		cli := "docker"
		if d.libpod != nil && !v.scope.shared {
			cli = "podman"
		}
		_, err := exec.LookPath(cli)
		v.scope.shell = err == nil
	}
	var info struct {
		ID              string
		CgroupDriver    string
		SecurityOptions []string
	}
	if err := d.get(ctx, "/info", &info); err != nil {
		return err
	}
	if !v.scope.shared && slices.Contains(info.SecurityOptions, "name=rootless") {
		v.scope.rootless = true
		if !cfg.Host && cfg.Socket == "" && os.Geteuid() != 0 {
			v.scope.nsenter, _ = exec.LookPath("nsenter")
		}
	}
	v.update = engineUpdate{api: d, userns: slices.Contains(info.SecurityOptions, "name=userns"), ID: info.ID, Engine: "own", SelfProject: v.scope.project, SelfService: v.scope.service}
	// Without separate cgroups Docker may return the whole workspace's
	// counters for every container. Podman can instead reject each call.
	v.update.noStats = info.CgroupDriver == "none"
	if v.scope.shared {
		v.update.Engine = "shared"
	} else {
		v.update.sidecar = sidecar
	}

	// Attach first so a change during the initial list is never missed.
	events, stop := v.subscribe(ctx)
	v.update.events = events != nil
	defer stop()
	if err := v.refresh(ctx, nil); err != nil {
		return err
	}
	publish(v.update)
	if events == nil {
		return errDockerEvents // fall back to listing while events are unavailable
	}
	stats := time.NewTicker(dockerSamplePeriod)
	defer stats.Stop()
	relist := time.NewTicker(time.Minute)
	defer relist.Stop()
	dirty := make(map[string]bool)
	var flush <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-events:
			if !ok {
				return errDockerEvents
			}
			switch event.Action {
			case "kill", "stop":
				v.exits[event.ID] = dockerStopped
			case "die":
				// "stop" may arrive before or after "die".
				if v.exits[event.ID] != dockerStopped {
					v.exits[event.ID] = exitedOnOwn
				}
			case "start", "remove", "destroy":
				delete(v.exits, event.ID)
			}
			dirty[event.ID] = true
			if flush == nil {
				flush = time.After(100 * time.Millisecond)
			}
			continue
		case <-flush:
			if err := v.refresh(ctx, dirty); err != nil {
				return err
			}
		case <-relist.C:
			if err := v.refresh(ctx, nil); err != nil {
				return err
			}
		case <-stats.C:
			// Recheck ownership before stats. The host's project filter
			// can also miss a network change on the workspace itself.
			if v.scope.shared {
				if err := v.refresh(ctx, dirty); err != nil {
					return err
				}
				clear(dirty)
			} else if len(v.update.Containers) == 0 {
				continue
			}
			if len(v.update.Containers) != 0 {
				v.sample(ctx)
			}
			publish(v.update)
			continue
		}
		clear(dirty)
		flush = nil
		publish(v.update)
	}
}

type dockerEvent struct {
	ID, Type, Action string
	Actor            struct {
		ID         string
		Attributes map[string]string
	}
}

func (v *dockerView) subscribe(ctx context.Context) (<-chan dockerEvent, func()) {
	filters := v.filters()
	filters["type"] = []string{"container"}
	filters["event"] = []string{
		"create", "start", "restart", "die", "stop", "kill", "oom",
		"pause", "unpause", "destroy", "remove", "rename", "health_status", "update",
	}
	if !v.scope.host {
		// Forwardable addresses can change on either end without a
		// container event.
		filters["type"] = append(filters["type"], "network")
		filters["event"] = append(filters["event"], "connect", "disconnect")
	}
	ctx, cancel := context.WithCancel(ctx)
	// Bound the handshake without imposing a deadline on the stream.
	timer := time.AfterFunc(5*time.Second, cancel)
	r, err := v.api.request(ctx, http.MethodGet, "/events?filters="+dockerFilters(filters))
	timer.Stop()
	if err != nil {
		cancel()
		return nil, func() {}
	}
	events := make(chan dockerEvent, 128)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(events)
		defer r.Body.Close()
		sc := bufio.NewScanner(r.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var e dockerEvent
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				return
			}
			if e.ID == "" {
				e.ID = e.Actor.ID
			}
			if e.Type == "network" {
				e.ID = e.Actor.Attributes["container"]
			}
			if !dockerID.MatchString(e.ID) {
				continue
			}
			if !v.scope.shared && v.guard != nil && e.Actor.Attributes[tapLabel] == "" {
				v.guard.event(ctx, v.api, e)
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return events, func() {
		cancel()
		<-done
	}
}

func (v *dockerView) filters() map[string][]string {
	f := make(map[string][]string)
	if v.scope.host {
		f["label"] = []string{dockerComposeLabel + "project=" + v.scope.project}
		if dir := v.scope.projectDir; dir != "" {
			f["label"] = append(f["label"], dockerComposeLabel+"project.working_dir="+dir)
		}
	}
	return f
}

func dockerFilters(filters map[string][]string) string {
	raw, _ := json.Marshal(filters)
	return url.QueryEscape(string(raw))
}

// Bound engine concurrency, including on a busy shared host.
func dockerParallel(n int, fn func(int)) {
	var wg sync.WaitGroup
	for i := range min(8, n) {
		wg.Go(func() {
			for j := i; j < n; j += 8 {
				fn(j)
			}
		})
	}
	wg.Wait()
}

// A burst of Compose events costs one list and an inspect for each changed
// visible container. The periodic full list refreshes every inspection.
func (v *dockerView) refresh(ctx context.Context, dirty map[string]bool) error {
	var all []dockerSummary
	if err := v.api.get(ctx, "/containers/json?all=1&filters="+dockerFilters(v.filters()), &all); err != nil {
		return err
	}
	slices.SortFunc(all, func(a, b dockerSummary) int { return strings.Compare(a.ID, b.ID) })
	all = slices.CompactFunc(all, func(a, b dockerSummary) bool { return a.ID == b.ID })
	v.scope.checkWorkspace(all)
	if v.scope.shared && !v.scope.host {
		snapshot := v.scope
		v.update.sharedScope = &snapshot
	}
	if v.scope.self != "" {
		self := slices.IndexFunc(all, func(c dockerSummary) bool { return strings.HasPrefix(c.ID, v.scope.self) })
		if !v.scope.host && v.scope.shared != (self >= 0) {
			return errors.New("Docker list and inspect disagree about the instance")
		}
		if self >= 0 {
			networks := v.scope.instanceNetworks(all, all[self].NetworkSettings.Networks)
			// Forward actions depend on both endpoints. A connect event
			// on the workspace alone leaves the service inspections clean.
			if !sameEndpoints(v.scope.networks, networks) {
				dirty = nil
			}
			v.scope.networks = networks
		}
	}
	v.update.Other, v.update.Finished = 0, 0
	v.update.Containers, v.update.Clusters = nil, nil
	v.update.receivers = make(map[string]bool)
	v.update.reserved = make(map[networkName]bool)
	var ids []string
	for _, c := range all {
		if !dockerID.MatchString(c.ID) || c.ID == v.scope.self {
			continue
		}
		if c.Labels[tapLabel] != "" {
			if c.State == "running" {
				for _, name := range c.Names {
					v.update.receivers[strings.TrimPrefix(name, "/")] = true
				}
			}
			continue
		}
		if !v.scope.includes(c) {
			if !v.scope.host {
				v.update.Other++
			}
			continue
		}
		if c.hidden() {
			v.update.exclude(c)
			continue
		}
		if node, ok := c.cluster(); ok {
			v.update.exclude(c)
			if !v.scope.host && node.Name != "" {
				v.update.Clusters = append(v.update.Clusters, node)
			}
			continue
		}
		if prev := v.entries[c.ID]; v.scope.shared && dirty != nil && prev != nil && !sameEndpoints(prev.links, c.NetworkSettings.Networks) {
			dirty[c.ID] = true
		}
		ids = append(ids, c.ID)
	}
	next := make([]*dockerEntry, len(ids))
	failed := make([]bool, len(ids))
	now := time.Now()
	dockerParallel(len(ids), func(j int) {
		id := ids[j]
		prev := v.entries[id]
		if dirty != nil && !dirty[id] && prev != nil {
			next[j] = prev
			return
		}
		var i dockerInspect
		if err := v.api.get(ctx, "/containers/"+id+"/json", &i); err != nil || i.ID != id {
			if !errors.Is(err, os.ErrNotExist) {
				failed[j] = true
				next[j] = prev
			}
			return
		}
		e := &dockerEntry{}
		if v.scope.shared {
			e.links = i.NetworkSettings.Networks
		}
		next[j] = e
		if i.finished(now) {
			e.reserved = i.reservedNames()
			return
		}
		var last container
		if prev != nil {
			last = prev.container
		}
		e.container = v.api.describe(ctx, &i, v.scope, last, v.exits[id])
		if prev != nil && last.Node != nil && last.Started.Equal(e.Started) && i.State.Status == "running" {
			e.cpu = prev.cpu
			e.Node.Cpu, e.Node.Memory = last.Node.Cpu, last.Node.Memory
		}
	})
	v.update.Detail = ""
	v.update.ambiguous = v.scope.ambiguous || v.scope.unmatched || v.scope.missingProjectDir() || v.scope.movedFrom != ""
	if v.scope.missingProjectDir() {
		v.update.Detail = missingComposeDir
	} else if v.scope.movedFrom != "" {
		v.update.Detail = "Fleet hides containers it can only match by the old checkout path. Recreate them from the new path."
	} else if v.scope.ambiguous || v.scope.unmatched {
		v.update.Detail = "Fleet hides containers it cannot match to this checkout. Use a unique workspace path or bind a file from the host checkout."
	}
	if slices.Contains(failed, true) {
		v.update.Detail = "Some containers could not be inspected."
	}
	v.entries = make(map[string]*dockerEntry, len(ids))
	for j, e := range next {
		if e == nil {
			continue
		}
		v.entries[ids[j]] = e
		if e.Node == nil {
			v.update.Finished++
			for _, k := range e.reserved {
				v.update.reserved[k] = true
			}
		} else {
			v.update.Containers = append(v.update.Containers, e.container)
		}
	}
	v.explainAccess()
	for id := range v.exits {
		// Docker reports every signal as "kill", including a reload.
		// A process seen alive afterwards may still crash independently.
		if e := v.entries[id]; e == nil || e.Node == nil || isLive(e.Node) {
			delete(v.exits, id)
		}
	}
	return ctx.Err()
}

// The desktop hides actions it cannot run. Explain the constraints that
// apply to the visible services, including a privileged socket retry where
// the observer can read Docker but the session user cannot open a shell.
func (v *dockerView) explainAccess() {
	var running, internal bool
	for _, c := range v.update.Containers {
		if n := c.Node; isLive(n) {
			running = true
			if len(n.Ports) > 0 && len(n.Forwardable) == 0 && len(n.Published) == 0 {
				internal = true
			}
		}
	}
	if !running {
		return
	}
	detail := v.update.Detail
	if v.update.noStats {
		detail += " This engine does not measure CPU and memory separately for each container."
	}
	if !v.scope.host && !v.scope.shell {
		if v.api.libpod != nil && !v.scope.shared {
			detail += " Container shells need the Podman CLI in this instance."
		} else {
			detail += " Container shells need the Docker CLI and socket access for the instance user."
		}
	}
	if internal && v.scope.shared {
		detail += " Forwarding needs a TCP port on a network shared with this instance."
	} else if internal && v.scope.rootless && v.scope.nsenter == "" {
		detail += " Forwarding private ports needs nsenter and the user who runs the rootless engine."
	}
	v.update.Detail = strings.TrimSpace(detail)
}

type dockerCPU struct {
	Usage struct {
		Total  uint64   `json:"total_usage"`
		PerCPU []uint64 `json:"percpu_usage"`
	} `json:"cpu_usage"`
	System uint64 `json:"system_cpu_usage"`
	Online uint32 `json:"online_cpus"`
}

func (c dockerCPU) percent(prev dockerCPU) *float64 {
	if prev.System == 0 || c.System <= prev.System || c.Usage.Total < prev.Usage.Total {
		return nil
	}
	cores := max(1, int(c.Online), len(c.Usage.PerCPU))
	pct := 100 * float64(cores) * float64(c.Usage.Total-prev.Usage.Total) / float64(c.System-prev.System)
	return &pct
}

func (v *dockerView) sample(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cs := slices.Clone(v.update.Containers)
	dockerParallel(len(cs), func(j int) {
		c := &cs[j]
		if c.Node.Status != "running" && c.Node.Status != "unhealthy" && c.Node.Status != "starting" {
			return
		}
		var stats struct {
			CPU    dockerCPU `json:"cpu_stats"`
			Memory struct {
				Usage *uint64           `json:"usage"`
				Stats map[string]uint64 `json:"stats"`
			} `json:"memory_stats"`
		}
		e := v.entries[c.ID]
		n := proto.CloneOf(c.Node)
		c.Node = n
		c.checkWorker("/proc", time.Now())
		e.Node = n
		if v.update.noStats {
			return
		}
		if v.api.get(ctx, "/containers/"+c.ID+"/stats?stream=false&one-shot=true", &stats) != nil {
			return
		}
		n.Cpu, e.cpu = stats.CPU.percent(e.cpu), stats.CPU
		n.Memory = stats.Memory.Usage
		if n.Memory != nil {
			cache := max(stats.Memory.Stats["total_inactive_file"], stats.Memory.Stats["inactive_file"])
			if *n.Memory >= cache {
				*n.Memory -= cache
			}
		}
	})
	v.update.Containers = cs
}
