package appview

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func clusterTarget(name string) string { return "\x00cluster/" + name }

type clusterStart struct {
	name, driver, engineID, selfID, workspace string
	checkout                                  *Checkout
	ids                                       []string
}

func (s clusterStart) token() string {
	return actionToken(s.engineID, s.name, s.driver, strings.Join(s.ids, ","))
}

func (s clusterStart) available() bool {
	if len(s.ids) == 0 || s.engineID == "" || !kubeName.MatchString(s.name) {
		return false
	}
	switch s.driver {
	case "kind":
		// kind has no start command. Only resume the exact node containers.
		return true
	case "minikube":
		// minikube start creates a new cluster for an unknown profile.
		// Require the existing Docker profile in the user's own home.
		home := os.Getenv("MINIKUBE_HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if !filepath.IsAbs(home) {
			return false
		}
		if filepath.Base(home) != ".minikube" {
			home = filepath.Join(home, ".minikube")
		}
		var profile struct{ Name, Driver string }
		if !readDockerConfig(filepath.Join(home, "profiles", s.name, "config.json"), &profile) ||
			profile.Name != s.name || profile.Driver != "docker" {
			return false
		}
	case "k3d":
		if !kubeName.MatchString(strings.TrimPrefix(s.name, "k3d-")) {
			return false
		}
	default:
		return false
	}
	_, err := exec.LookPath(s.driver)
	return err == nil
}

func (in kubeInput) offerStart(p part, e kubeEndpoint, c *fleetgrpc.AppCluster) {
	if !e.hasNode || e.remote || c.State != "off" || in.UnknownNodes {
		return
	}
	s := clusterStart{name: e.name, engineID: in.EngineID, selfID: in.SelfID, workspace: in.Workspace, checkout: in.Checkout}
	for _, node := range in.Nodes {
		if node.Name != e.name {
			continue
		}
		if !node.Stopped || !dockerID.MatchString(node.ID) || s.driver != "" && s.driver != node.Driver {
			return
		}
		s.driver = node.Driver
		s.ids = append(s.ids, node.ID)
	}
	if !s.available() || s.driver == "kind" && e.server == "" {
		return
	}
	slices.Sort(s.ids)
	c.CanStart, c.ActionToken = true, s.token()
	p.Targets[clusterTarget(c.Name)] = target{Action: s.run}
}

// Re-list before invoking a cluster CLI: those CLIs take a profile name,
// which could now identify a different (or larger) set of nodes.
func (s clusterStart) current(ctx context.Context, d *dockerAPI) bool {
	var info struct{ ID string }
	if d.ping(ctx) != nil || d.get(ctx, "/info", &info) != nil || info.ID != s.engineID {
		return false
	}
	scope := dockerScope{workspace: s.workspace, recorded: s.checkout}
	if s.selfID != "" {
		var me dockerInspect
		if d.get(ctx, "/containers/"+s.selfID+"/json", &me) != nil || !dockerID.MatchString(me.ID) || !strings.HasPrefix(me.ID, s.selfID) {
			return false
		}
		scope.setSelf(&me)
	}
	var all []dockerSummary
	if d.get(ctx, "/containers/json?all=1", &all) != nil {
		return false
	}
	scope.checkWorkspace(all)
	var ids []string
	for _, c := range all {
		n, ok := c.cluster()
		if !ok || n.Name != s.name {
			continue
		}
		if n.Driver != s.driver || !n.Stopped || c.hidden() || !scope.includes(c) {
			return false
		}
		ids = append(ids, n.ID)
	}
	slices.Sort(ids)
	return slices.Equal(ids, s.ids)
}

func (s clusterStart) run(ctx context.Context, action string) error {
	socket := dockerSocket()
	d := newDockerAPI(socket)
	defer d.client.CloseIdleConnections()
	if action != "start-cluster" || socket == "" || !s.available() || !s.current(ctx, d) {
		return errors.New("the local cluster changed or is no longer available")
	}
	var cmd *exec.Cmd
	switch s.driver {
	case "kind":
		for _, id := range s.ids {
			r, err := d.request(ctx, http.MethodPost, "/containers/"+id+"/start")
			if err != nil {
				return errors.New("could not start the kind nodes in Docker")
			}
			r.Body.Close()
		}
		return nil
	case "minikube":
		cmd = exec.CommandContext(ctx, "minikube", "start", "--profile="+s.name, "--driver=docker", "--keep-context")
	case "k3d":
		cmd = exec.CommandContext(ctx, "k3d", "cluster", "start", strings.TrimPrefix(s.name, "k3d-"))
	}
	protectChild(cmd)
	cmd.Env = append(os.Environ(), "DOCKER_CONTEXT=", "DOCKER_HOST=unix://"+socket, "MINIKUBE_WANTUPDATENOTIFICATION=false", "MINIKUBE_WANTREPORTERRORPROMPT=false")
	if cmd.Run() != nil {
		return errors.New("could not start the " + s.driver + " cluster, check its status in the instance")
	}
	return nil
}

// Publish progress to all viewers. A successful Docker start alone doesn't
// mean the Kubernetes API is responding yet.
func (r *requests) clusterProgress(v *View, nodes []clusterNode) {
	for _, req := range r.active {
		if req.ready == nil {
			continue
		}
		c := v.cluster(req.cmd.Target)
		if c == nil {
			continue
		}
		c.CanStart, c.Starting, c.ActionToken = false, true, ""
		c.Detail = "Starting " + c.Name + "…"
		if c.State == "on" {
			c.Detail = "Cluster ready"
			select {
			case req.ready <- struct{}{}:
			default:
			}
		} else if slices.ContainsFunc(nodes, func(n clusterNode) bool { return n.Name == c.Name && n.Running }) {
			c.Detail = "Waiting for Kubernetes…"
		}
	}
}
