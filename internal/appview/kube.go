package appview

import (
	"context"
	"io"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

// Only read the routing fields. In particular, listing a context must never
// run its credential plugin or look up its server in DNS.
type kubeConfig struct {
	Clusters []struct {
		Name    string
		Cluster kubeServer
	}
	Contexts []struct {
		Name    string
		Context kubeContext
	}
	Users []struct {
		Name string
		User struct {
			Exec     *struct{}
			Provider *struct{} `yaml:"auth-provider"`
		}
	}
}

type kubeServer struct {
	Server string
	Proxy  string `yaml:"proxy-url"`
}

type kubeContext struct{ Cluster, User, Namespace string }

var kubeNamespace = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

type kubeEndpoint struct {
	name, context, server   string
	route                   kubeContext
	hasNode, remote         bool
	remoteShell, remoteLogs bool
	detail                  string
}

type kubeRoutes struct {
	contexts map[string]kubeContext
	servers  map[string]kubeServer
	plugins  map[string]bool
}

func loadKubeRoutes() kubeRoutes {
	files := filepath.SplitList(os.Getenv("KUBECONFIG"))
	if len(files) == 0 {
		if home, err := os.UserHomeDir(); err == nil {
			files = []string{filepath.Join(home, ".kube", "config")}
		}
	}
	// KUBECONFIG merges definitions by name, with the first file winning.
	r := kubeRoutes{make(map[string]kubeContext), make(map[string]kubeServer), make(map[string]bool)}
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		var config kubeConfig
		err = yaml.NewDecoder(io.LimitReader(f, 8<<20)).Decode(&config)
		f.Close()
		if err != nil {
			continue
		}
		for _, c := range config.Contexts {
			if _, ok := r.contexts[c.Name]; !ok {
				r.contexts[c.Name] = c.Context
			}
		}
		for _, c := range config.Clusters {
			if _, ok := r.servers[c.Name]; !ok {
				r.servers[c.Name] = c.Cluster
			}
		}
		for _, u := range config.Users {
			if _, ok := r.plugins[u.Name]; !ok {
				r.plugins[u.Name] = u.User.Exec != nil || u.User.Provider != nil
			}
		}
	}
	return r
}

func kubeEndpoints(input kubeInput) []kubeEndpoint {
	r := loadKubeRoutes()
	// An address matching a *visible* node or a loopback literal is local.
	// A familiar context name alone proves nothing. Proxies and credentials
	// that can run programs also require an explicit selection.
	nodes := make(map[string]bool)
	owners := make(map[string]clusterNode)
	for _, n := range input.Nodes {
		if n.Name == "" || len(n.Name) > 256 || maskText(n.Name) != n.Name {
			continue
		}
		nodes[n.Name] = nodes[n.Name] || n.Running
		for _, ip := range n.IPs {
			if _, err := netip.ParseAddr(ip); err == nil && !owners[ip].Running {
				owners[ip] = n
			}
		}
	}
	var out []kubeEndpoint
	used := make(map[string]bool)
	active := make(map[string]bool)
	_, lookupErr := exec.LookPath("kubectl")
	for _, name := range slices.Sorted(maps.Keys(r.contexts)) {
		c := r.contexts[name]
		if name == "" || len(name) > 256 || maskText(name) != name || strings.ContainsAny(name, "\r\n\x00") {
			continue
		}
		server := r.servers[c.Cluster]
		e := kubeEndpoint{name: name, context: name, server: server.Server, route: c}
		u, err := url.Parse(e.server)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			continue
		}
		host := u.Hostname()
		ip, _ := netip.ParseAddr(host)
		owner := owners[host]
		node := owner.Name
		if node == "" {
			node = c.Cluster
			if _, ok := nodes[node]; !ok {
				node = name
			}
		}
		running, found := nodes[node]
		local := owner.Name != "" || ip.IsLoopback() || host == "localhost" || (ip.IsUnspecified() && found)
		e.remote = !local || server.Proxy != "" || r.plugins[c.User] || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/")
		if e.remote {
			if !slices.Contains(input.Contexts, name) {
				e.server = ""
			} else if c.Namespace != "" && !kubeNamespace.MatchString(c.Namespace) {
				e.detail = "Invalid namespace in this context."
			}
		} else {
			if used[node] || active[e.server] {
				continue
			}
			active[e.server] = true
			if found {
				used[node] = true
				e.name, e.hasNode = node, true
				if !running || owner.Name != "" && !owner.Running {
					e.detail = "Cluster stopped"
				}
			}
		}
		if lookupErr != nil && e.server != "" && e.detail == "" {
			e.detail = "Install kubectl in this instance to read the cluster."
		}
		out = append(out, e)
	}

	// minikube stop removes its context but leaves the stopped node.
	for _, name := range slices.Sorted(maps.Keys(nodes)) {
		if !used[name] {
			detail := "Cluster stopped"
			if nodes[name] {
				detail = "Set up a local Kubernetes context for this cluster."
			}
			out = append(out, kubeEndpoint{name: name, hasNode: true, detail: detail})
		}
	}
	return out
}

type kubeResult struct {
	part
	uid, detail string
	online      bool
}

// watchKube reconciles changes to Docker's node set, explicit selections and
// kubeconfig itself. A proxy belongs to just one endpoint for its lifetime.
func watchKube(ctx context.Context, saved []ClusterMemory, changes <-chan kubeInput, publish func(part)) {
	type worker struct {
		cancel context.CancelFunc
		view   kubeResult
	}
	type report struct {
		worker *worker
		view   kubeResult
	}
	memory := make(map[string]ClusterMemory)
	for _, m := range saved {
		memory[m.Name] = m
	}
	workers := make(map[kubeEndpoint]*worker)
	reports := make(chan report)
	var wg sync.WaitGroup
	defer func() {
		for _, w := range workers {
			w.cancel()
		}
		wg.Wait()
	}()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var input kubeInput
	var haveInput bool
	var endpoints []kubeEndpoint
	for {
		refresh := true
		select {
		case <-ctx.Done():
			return
		case in, ok := <-changes:
			if !ok {
				return
			}
			input, haveInput = in, true
		case <-ticker.C:
			// The first Docker listing establishes which saved clusters
			// still have a node. An empty input before then proves nothing.
			if !haveInput {
				continue
			}
		case r := <-reports:
			r.worker.view = r.view
			refresh = false
		}
		if refresh {
			endpoints = kubeEndpoints(input)
			for e, w := range workers {
				if !slices.Contains(endpoints, e) {
					w.cancel()
					delete(workers, e)
				}
			}
			for _, e := range endpoints {
				if e.server == "" || e.detail != "" || workers[e] != nil {
					continue
				}
				child, cancel := context.WithCancel(ctx)
				w := &worker{cancel: cancel}
				workers[e] = w
				wg.Go(func() {
					watchKubeCluster(child, e, func(v kubeResult) {
						select {
						case reports <- report{w, v}:
						case <-child.Done():
						}
					})
				})
			}
		}

		p := part{Sources: &fleetgrpc.AppSources{}, Targets: make(map[string]target)}
		for _, e := range endpoints {
			v := kubeResult{detail: e.detail}
			if w := workers[e]; w != nil {
				v = w.view
			}
			cluster := &fleetgrpc.AppCluster{Name: maskText(e.name), Context: e.context, State: "off", Detail: v.detail}
			switch {
			case e.remote && e.server == "":
				cluster.State = "remote"
			case v.online:
				cluster.State = "on"
			}
			input.offerStart(p, e, cluster)
			p.Sources.Clusters = append(p.Sources.Clusters, cluster)
			var m ClusterMemory
			if e.hasNode {
				m = kubeMemory(memory[e.name], cluster.Name, v)
				if m.UID != "" {
					p.Memory = append(p.Memory, m)
					if !v.online {
						v.Groups, v.Nodes = m.Groups, m.Nodes
					}
				}
			}
			p.Groups = append(p.Groups, v.Groups...)
			for _, n := range v.Nodes {
				if at := m.ScaledDown[n.ActionToken]; at > 0 && n.Since == nil {
					n = proto.CloneOf(n)
					n.Since = &at
				}
				p.Nodes = append(p.Nodes, n)
			}
			for id, t := range v.Targets {
				if t.workload != nil {
					t.Action = t.workload.action(max(1, m.Replicas[t.workload.uid]))
				}
				p.Targets[id] = t
			}
		}
		if input.UnknownNodes {
			// An unavailable engine cannot confirm node deletion. Keep
			// the saved map without advertising any unverified node.
			p.Memory = saved
		} else {
			saved = p.Memory
			clear(memory)
			for _, m := range saved {
				memory[m.Name] = m
			}
		}
		publish(p)
	}
}

// Keep just the stopped map. Stats, exit codes and a former pod's handles
// would all be misleading after the node stops. Never reuse a different UID.
func kubeMemory(last ClusterMemory, name string, v kubeResult) ClusterMemory {
	if !v.online && (v.uid == "" || last.UID == v.uid) {
		return last
	}
	m := ClusterMemory{Name: name, UID: v.uid, Groups: v.Groups}
	m.Replicas = make(map[string]uint32)
	for _, t := range v.Targets {
		if k := t.workload; k != nil && k.kind != "DaemonSet" {
			if k.replicas > 0 {
				m.Replicas[k.uid] = k.replicas
			} else if last.UID == v.uid && last.Replicas[k.uid] > 0 {
				m.Replicas[k.uid] = last.Replicas[k.uid]
			}
		}
	}
	for _, live := range v.Nodes {
		// Kubernetes has no scale timestamp. The token identifies the
		// cluster, controller UID and generation, even across helper restarts.
		if live.Since == nil && live.ActionToken != "" && slices.Contains(live.Actions, "start") {
			if m.ScaledDown == nil {
				m.ScaledDown = make(map[string]int64)
			}
			at := last.ScaledDown[live.ActionToken]
			if at == 0 || last.UID != v.uid {
				at = time.Now().UnixMilli()
			}
			m.ScaledDown[live.ActionToken] = at
		}
		n := proto.CloneOf(live)
		n.Status, n.Reason, n.Cause = "stopped", "Cluster stopped", ""
		n.Actions, n.Shell, n.ExitCode, n.Since = nil, nil, nil, nil
		n.ActionToken = ""
		n.Forwardable = nil
		n.Cpu, n.Memory, n.Restarts = nil, nil, nil
		if n.Replicas != nil {
			n.Replicas.Ready = 0
		}
		m.Nodes = append(m.Nodes, n)
	}
	return m
}
