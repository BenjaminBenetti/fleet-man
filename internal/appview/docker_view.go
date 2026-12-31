package appview

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

type dockerState struct {
	Status                        string
	Paused, Restarting, OOMKilled bool
	ExitCode                      int32
	Error                         string
	StartedAt, FinishedAt         time.Time
	Health                        struct {
		Status        string
		FailingStreak int
	}
}

type dockerInspect struct {
	dockerMeta
	Name, Path string
	Args       []string
	Config     struct {
		Image        string
		Env          []string
		Tty          bool
		Labels       map[string]string
		ExposedPorts map[string]struct{}
	}
	HostConfig struct {
		AutoRemove, PublishAllPorts bool
		NetworkMode                 string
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

func (s dockerState) apply(n *fleetgrpc.AppNode, exit dockerExit) {
	since := s.StartedAt
	switch {
	case s.Status == "paused" || s.Paused:
		n.Status, n.Reason = "stopped", "The container is paused."
		since = time.Time{}
	case s.Status == "created":
		n.Status, n.Reason = "starting", "The container has been created."
		if s.Error != "" {
			n.Status, n.Reason = "failing", "Docker could not start the container."
		}
	case s.Status == "running" && !s.Restarting:
		n.Status = "running"
		switch s.Health.Status {
		case "starting":
			n.Status, n.Reason = "starting", "Waiting for the health check."
		case "unhealthy":
			n.Status, n.Cause, n.Reason = "unhealthy", "Health check failing", "The health check failed."
			if s.Health.FailingStreak > 1 {
				n.Reason = fmt.Sprintf("The health check failed %d times in a row.", s.Health.FailingStreak)
			}
			since = time.Time{} // StartedAt does not say when it became unhealthy
		}
	default:
		since = s.FinishedAt
		code := s.ExitCode
		n.ExitCode = &code
		n.Reason = fmt.Sprintf("Exited with code %d.", code)
		switch {
		case s.OOMKilled:
			n.Status, n.Cause, n.Reason = "failing", "Out of memory", "The container ran out of memory."
		case s.Status == "restarting" || s.Restarting:
			n.Status, n.Cause = "failing", "Restarting"
			n.Reason = fmt.Sprintf("Starting again after exit code %d.", code)
		case s.Status == "dead":
			n.Status, n.Reason = "failing", "Docker could not remove the container."
		case exit == dockerStopped || code == 0 || exit == exitUnobserved && (code == 130 || code == 137 || code == 143 || code == 255):
			n.Status = "stopped"
		default:
			n.Status = "failing"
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

func (i *dockerInspect) ports(n *fleetgrpc.AppNode, local bool) {
	// Use the assigned port, including one Docker picked at run time.
	// The port published by a shared engine belongs to the host, unless
	// the instance is also using the host's network namespace.
	add := func(key string) {
		private, _, _ := strings.Cut(key, "/")
		if p, err := strconv.ParseUint(private, 10, 16); err == nil && p > 0 {
			n.Ports = append(n.Ports, uint32(p))
		}
	}
	for key, bindings := range i.NetworkSettings.Ports {
		add(key)
		if !local || !strings.HasSuffix(key, "/tcp") || i.State.Status != "running" {
			continue
		}
		for _, b := range bindings {
			switch b.HostIP {
			case "", "0.0.0.0", "127.0.0.1", "::", "::1":
				if p, err := strconv.ParseUint(b.HostPort, 10, 16); err == nil && p > 0 {
					n.Published = append(n.Published, uint32(p))
				}
			}
		}
	}
	slices.Sort(n.Published)
	n.Published = slices.Compact(n.Published)
	for key := range i.Config.ExposedPorts {
		add(key)
	}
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
	i.State.apply(n, exit)
	i.ports(n, scope.localPorts)
	t := d.target(scope, i.ID, i.Config.Tty, i.State.Status, i.State.StartedAt)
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
			n.Shell = &fleetgrpc.AppShell{DockerId: i.ID}
		}
	}
	l := i.Config.Labels
	c := container{
		ID: i.ID, Node: n, Target: t,
		Project: l[dockerComposeLabel+"project"], Service: l[dockerComposeLabel+"service"],
		Dir: l[dockerComposeLabel+"project.working_dir"], Number: l[dockerComposeLabel+"container-number"],
		OneOff: strings.EqualFold(l[dockerComposeLabel+"oneoff"], "true"), Depends: l[dockerComposeLabel+"depends_on"],
		AutoRemove: i.HostConfig.AutoRemove, Started: i.State.StartedAt,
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
