package appview

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

type dockerState struct {
	Status                        string
	PID                           int
	Paused, Restarting, OOMKilled bool
	ExitCode                      int32
	Error                         string
	StartedAt, FinishedAt         time.Time
	Health                        struct {
		Status        string
		FailingStreak int
		Log           []struct {
			ExitCode int
			Output   string
			End      time.Time
		}
	}
}

type dockerInspect struct {
	dockerMeta
	Name, Path string
	Created    time.Time
	Args       []string
	Config     struct {
		Image        string
		Env          []string
		Tty          bool
		Labels       map[string]string
		ExposedPorts map[string]struct{}
		Healthcheck  struct {
			Retries  int
			Interval time.Duration
		}
	}
	HostConfig struct {
		AutoRemove, PublishAllPorts bool
		NetworkMode                 string
		ExtraHosts, DNS, DNSSearch  []string
		Memory                      int64
		PortBindings                map[string][]dockerBinding
		RestartPolicy               struct{ Name string }
		LogConfig                   struct{ Type string }
	}
	State        dockerState
	RestartCount uint32
}

// After a reconnect inspect alone cannot distinguish a signal sent from
// inside the container from a Docker stop or an engine shutdown. Only use
// the conventional shutdown codes as a fallback for an unobserved exit.
type dockerExit uint8

const (
	exitUnobserved dockerExit = iota
	dockerStopped
	exitedOnOwn
)

var healthHTTPStatus = regexp.MustCompile(`(?i)(?:^|\bhttp(?:/[\d.]+)?\s+|\breturned(?: error)?[: ]+|\bstatus(?: code)?[: =]+)([45]\d\d)\b`)

func (s dockerState) failedCheck() (cause, reason string) {
	cause, reason = "Health check failing", "Health check failing"
	for _, check := range slices.Backward(s.Health.Log) {
		if check.ExitCode == 0 {
			continue
		}
		// Docker retains up to 4 KiB per check. Mask before selecting a
		// line, so a multi-line credential cannot become the explanation.
		out := check.Output[:min(len(check.Output), 8192)]
		for raw := range strings.SplitSeq(maskText(strings.ReplaceAll(out, "\r", "\n")), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "+ ") || strings.HasPrefix(line, "% Total") ||
				strings.HasPrefix(line, "Dload ") || strings.Contains(line, "--:--:--") {
				continue
			}
			if r := []rune(line); len(r) > 240 {
				line = string(r[:239]) + "…"
			}
			reason += ": " + line
			if match := healthHTTPStatus.FindStringSubmatch(line); match != nil {
				cause = "Health check " + match[1]
			}
			break
		}
		break
	}
	if s.Health.FailingStreak > 1 {
		reason += fmt.Sprintf(" (%d consecutive failures)", s.Health.FailingStreak)
	}
	return cause, reason
}

func dockerMemory(bytes int64) string {
	if bytes <= 0 {
		return ""
	}
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if bytes%1024 != 0 || unit == "TiB" {
			return fmt.Sprintf("%d %s", bytes, unit)
		}
		bytes /= 1024
	}
	return ""
}

func (i *dockerInspect) healthSince(prev container) time.Time {
	h := i.State.Health
	previous := prev.Node != nil && prev.Started.Equal(i.State.StartedAt) && prev.Node.Since != nil
	if h.Status == "healthy" {
		if previous && prev.Node.Status == "running" {
			return time.UnixMilli(prev.Node.GetSince())
		}
		if previous {
			for _, check := range h.Log {
				if check.ExitCode == 0 && check.End.UnixMilli() > prev.Node.GetSince() {
					return check.End
				}
			}
		}
		return i.State.StartedAt
	}

	// Docker keeps only the last few probes. The check that exhausted
	// the retry budget is the transition, not the latest failure.
	retries := i.Config.Healthcheck.Retries
	if retries <= 0 {
		retries = 3
	}
	index := len(h.Log) - h.FailingStreak + retries - 1
	if index >= 0 && index < len(h.Log) {
		return h.Log[index].End
	}
	if previous && prev.Node.Status == "unhealthy" {
		return time.UnixMilli(prev.Node.GetSince())
	}
	if len(h.Log) == 0 {
		return time.Time{}
	}
	// On first discovery after rollover, count only completed intervals,
	// excluding the unknown durations of the missing checks.
	at := h.Log[0].End
	interval := i.Config.Healthcheck.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if index < 0 && -index <= int(at.Sub(i.State.StartedAt)/interval) {
		at = at.Add(time.Duration(index) * interval)
	}
	return at
}

func (i *dockerInspect) apply(n *fleetgrpc.AppNode, exit dockerExit, prev container) {
	s := i.State
	since := s.StartedAt
	switch {
	case s.Status == "paused" || s.Paused:
		n.Status, n.Reason = "stopped", "The container is paused."
		since = time.Time{}
	case s.Status == "created":
		since = i.Created
		n.Status, n.Reason = "starting", "The container has been created."
		if s.Error != "" {
			n.Status, n.Reason = "failing", "Docker could not start the container."
		}
	case s.Status == "running" && !s.Restarting:
		n.Status = "running"
		switch s.Health.Status {
		case "healthy":
			since = i.healthSince(prev)
		case "starting":
			n.Status, n.Reason = "starting", "Waiting for the health check."
		case "unhealthy":
			n.Status = "unhealthy"
			n.Cause, n.Reason = s.failedCheck()
			since = i.healthSince(prev)
		}
	default:
		since = s.FinishedAt
		code := s.ExitCode
		n.ExitCode = &code
		n.Reason = exitReason("", code)
		switch {
		case s.OOMKilled:
			n.Status, n.Cause = "failing", "Out of memory"
			n.Reason = exitReason(oomReason(dockerMemory(i.HostConfig.Memory)), code)
		case s.Status == "restarting" || s.Restarting:
			n.Status, n.Cause = "failing", "Crash loop"
			n.Reason = exitReason(n.Cause, code)
		case s.Status == "dead":
			n.Status, n.Reason = "failing", "Docker could not remove the container."
		case exit == dockerStopped || code == 0 || exit == exitUnobserved && (code == 130 || code == 137 || code == 143 || code == 255):
			n.Status = "stopped"
		default:
			n.Status = "failing"
		}
		if n.Status == "failing" {
			n.Reason = withRestarts(n.Reason, i.RestartCount)
		}
	}
	if !since.IsZero() {
		ms := since.UnixMilli()
		n.Since = &ms
	}
}

// Loose and one-off containers never enter the Compose memory. Avoid filling
// the map with short successful commands, even while the engine retains them.
func (i *dockerInspect) finished(now time.Time) bool {
	if i.State.Status != "exited" && i.State.Status != "dead" {
		return false
	}
	l := i.Config.Labels
	if l[dockerComposeLabel+"project"] != "" && l[dockerComposeLabel+"service"] != "" && !strings.EqualFold(l[dockerComposeLabel+"oneoff"], "true") {
		return false
	}
	end := i.State.FinishedAt
	if end.IsZero() || now.Sub(end) > 24*time.Hour {
		return true
	}
	policy := i.HostConfig.RestartPolicy.Name
	if policy != "" && policy != "no" || i.State.ExitCode != 0 || i.HostConfig.PublishAllPorts || len(i.HostConfig.PortBindings) > 0 {
		return false
	}
	return i.State.StartedAt.IsZero() || end.Sub(i.State.StartedAt) < time.Minute
}

func (i *dockerInspect) ports(n *fleetgrpc.AppNode, scope dockerScope) {
	canForward := i.State.Status == "running" && !i.State.Paused && i.forwardHost(scope) != ""
	add := func(key string, bindings []dockerBinding) {
		private, protocol, _ := strings.Cut(key, "/")
		port, err := strconv.ParseUint(private, 10, 16)
		if err != nil || port == 0 {
			return
		}
		n.Ports = append(n.Ports, uint32(port))
		if protocol != "tcp" || i.State.Status != "running" {
			return
		}
		// An assigned host port belongs to this instance only when the
		// engine is its own or it shares the host network namespace.
		published := false
		if scope.localPorts {
			for _, b := range bindings {
				switch b.HostIP {
				case "", "0.0.0.0", "127.0.0.1", "::", "::1":
					if p, err := strconv.ParseUint(b.HostPort, 10, 16); err == nil && p > 0 {
						n.Published = append(n.Published, uint32(p))
						published = true
					}
				}
			}
		}
		if !published && canForward {
			n.Forwardable = append(n.Forwardable, uint32(port))
		}
	}
	for key, bindings := range i.NetworkSettings.Ports {
		add(key, bindings)
	}
	for key := range i.Config.ExposedPorts {
		if _, ok := i.NetworkSettings.Ports[key]; !ok {
			add(key, nil)
		}
	}
	slices.Sort(n.Published)
	n.Published = slices.Compact(n.Published)
	slices.Sort(n.Forwardable)
	n.Forwardable = slices.Compact(n.Forwardable)
	n.Ports = append(n.Ports, n.Published...)
	slices.Sort(n.Ports)
	n.Ports = slices.Compact(n.Ports)
}

func (d *dockerAPI) identify(ctx context.Context, i *dockerInspect, prev container) Result {
	f := Facts{Image: i.Config.Image, Argv: append([]string{i.Path}, i.Args...), Env: make(map[string]bool)}
	for _, e := range i.Config.Env {
		name, _, _ := strings.Cut(e, "=")
		f.Env[name] = true
	}
	r := identify(f)
	if !r.NeedTop {
		return r
	}
	if prev.Node != nil && prev.Node.Product != "" && prev.Started.Equal(i.State.StartedAt) {
		return Result{Product: prev.Node.Product, Kind: prev.Node.Kind, Runtime: prev.Node.Runtime}
	}
	if i.State.Status != "running" {
		return r
	}
	var top struct{ Processes [][]string }
	if err := d.get(ctx, "/containers/"+i.ID+"/top?ps_args=-eo%20pid,args", &top); err != nil {
		return r
	}
	f.Procs = [][]string{}
	for _, row := range top.Processes {
		if len(row) >= 2 {
			f.Procs = append(f.Procs, strings.Fields(row[1]))
		}
	}
	return identify(f)
}

func (d *dockerAPI) describe(ctx context.Context, i *dockerInspect, scope dockerScope, prev container, exit dockerExit) container {
	id := d.identify(ctx, i, prev)
	restarts := i.RestartCount
	n := &fleetgrpc.AppNode{
		Name: maskText(strings.TrimPrefix(i.Name, "/")), Image: maskText(i.Config.Image),
		Kind: id.Kind, Product: id.Product, Runtime: id.Runtime, Restarts: &restarts,
	}
	// Podman's compatibility API can send "die" without "kill" or
	// "stop". Keep the panel's intent for exactly this run, including
	// across a relist. Never let it mask a crash after a restart.
	stop := prev.stopRequested
	if stop == nil || i.ID != prev.ID || !i.State.StartedAt.Equal(prev.Started) {
		stop = new(atomic.Bool)
	}
	if stop.Load() && i.State.Status == "exited" {
		exit = dockerStopped
	}
	i.apply(n, exit, prev)
	i.ports(n, scope)
	t := d.target(scope, i, stop)
	if len(n.Forwardable) > 0 {
		n.Actions = append(n.Actions, "forward")
		n.ActionToken = actionToken(i.ID, i.State.StartedAt.String(), i.forwardHost(scope))
	} else {
		t.Forward = nil
	}
	if i.HostConfig.LogConfig.Type == "none" {
		t.Logs = nil
	} else {
		n.Actions = append(n.Actions, "logs")
	}
	switch i.State.Status {
	case "created", "exited":
		n.Actions = append(n.Actions, "start")
		if n.Status == "failing" {
			n.Actions = append(n.Actions, "restart")
		}
	case "running", "restarting", "paused":
		n.Actions = append(n.Actions, "stop", "restart")
		if scope.shell && i.State.Status == "running" {
			n.Actions = append(n.Actions, "shell")
			if d.libpod != nil && !scope.shared {
				n.Shell = &fleetgrpc.AppShell{PodmanId: i.ID}
			} else {
				n.Shell = &fleetgrpc.AppShell{DockerId: i.ID, DockerSocket: scope.shellSocket}
			}
		}
	}
	l := i.Config.Labels
	c := container{
		stopRequested: stop,
		ID:            i.ID, Node: n, Target: t,
		Project: l[dockerComposeLabel+"project"], Service: l[dockerComposeLabel+"service"],
		Dir: l[dockerComposeLabel+"project.working_dir"], Number: l[dockerComposeLabel+"container-number"],
		OneOff: strings.EqualFold(l[dockerComposeLabel+"oneoff"], "true"), Depends: l[dockerComposeLabel+"depends_on"],
		AutoRemove: i.HostConfig.AutoRemove, Started: i.State.StartedAt,
	}
	private := !scope.host && !scope.shared
	if private {
		c.Networks = i.NetworkSettings.Networks
		c.Mode = i.HostConfig.NetworkMode
		c.Exporter = exporterSettings(i)
	}
	// A final running inspection can race PID teardown. Keep the last
	// evidence for this run until a listener proves otherwise.
	if n.Kind == "service" && n.Product == "" && len(n.Ports) == 0 && prev.Node.GetKind() == "worker" && c.Started.Equal(prev.Started) {
		n.Kind = "worker"
	}
	// Even a verified PID's listener table covers its entire network
	// namespace, which another project can join on a shared engine.
	if i.State.Status == "running" && private && i.HostConfig.NetworkMode != "host" &&
		!strings.HasPrefix(i.HostConfig.NetworkMode, "container:") {
		c.PID = i.State.PID
		c.checkWorker("/proc", time.Now())
	}
	for _, path := range strings.Split(l[dockerComposeLabel+"project.config_files"], ",") {
		if path == "" || path == "-" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(c.Dir, path)
		}
		if filepath.IsAbs(path) {
			c.Files = append(c.Files, scope.workspacePath(filepath.Clean(path)))
		}
	}
	c.Dir = scope.workspacePath(c.Dir)
	return c
}

// An empty EXPOSE list says nothing about undeclared listeners. Give the
// program a sample period to start, then recheck for late listeners at each
// sample. Never infer a worker from an unavailable or partial socket table.
func (c *container) checkWorker(proc string, now time.Time) {
	n := c.Node
	if c.PID <= 0 || c.OneOff || c.AutoRemove || n.Product != "" || len(n.Ports) != 0 ||
		(n.Kind != "service" && n.Kind != "worker") || n.Status == "starting" ||
		c.Started.IsZero() || now.Sub(c.Started) < dockerSamplePeriod {
		return
	}
	dir := c.processRoot(proc)
	if dir == nil {
		return
	}
	defer dir.Close()
	// If the process disappears during sampling, keep the last
	// observation of this run until Docker reports the exit.
	if listening, known := containerListening(dir); known {
		n.Kind = "service"
		if !listening {
			n.Kind = "worker"
		}
	}
}

// A socket-mounted engine can report an unrelated PID in this instance.
// Pin the process directory and require its full container id.
func (c *container) processRoot(proc string) *os.Root {
	if c.PID <= 0 || len(c.ID) != 64 {
		return nil
	}
	dir, err := os.OpenRoot(filepath.Join(proc, strconv.Itoa(c.PID)))
	if err != nil {
		return nil
	}
	data, err := dir.ReadFile("cgroup")
	if err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			if strings.HasSuffix(line, "/"+c.ID) || strings.HasSuffix(line, "/docker-"+c.ID+".scope") ||
				strings.HasSuffix(line, "/libpod-"+c.ID+".scope") {
				return dir
			}
		}
		// Rootless Docker and Podman without a cgroup manager leave all
		// children in the root cgroup. Verify the full ID on the same
		// pinned process before opening its network tables.
		if strings.TrimSpace(string(data)) == "0::/" {
			if mounts, err := dir.Open("mountinfo"); err == nil {
				defer mounts.Close()
				if dockerMountID(mounts) == c.ID {
					return dir
				}
			}
		}
	}
	dir.Close()
	return nil
}

func containerListening(dir *os.Root) (listening, known bool) {
	for _, table := range []string{"tcp", "tcp6", "udp", "udp6"} {
		f, err := dir.Open("net/" + table)
		if err != nil {
			return false, false
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		if !sc.Scan() || !strings.Contains(sc.Text(), "local_address") {
			return false, false
		}
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 {
				return false, false
			}
			// Docker's built-in DNS binds TCP and UDP on 127.0.0.11.
			if strings.HasPrefix(fields[1], "0B00007F:") {
				continue
			}
			if fields[3] == "0A" || table[0] == 'u' && fields[3] == "07" {
				return true, true // TCP LISTEN or an unconnected UDP socket
			}
		}
		if sc.Err() != nil {
			return false, false
		}
	}
	return false, true
}
