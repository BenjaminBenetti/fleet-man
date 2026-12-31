package appview

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

// History goes to the daemon, not the GUI. It contains no logs, commands,
// environment, raw labels or configuration text.
type History struct {
	Projects []project
	Clusters []ClusterMemory
}

type project struct {
	Engine, Name, Dir string
	Files             []string
	LastRun           int64
	Services          map[string]serviceRecord
}

type serviceRecord struct {
	Spec                   declaration
	Kind, Product, Runtime string
	RunImage               string `json:",omitempty"`
	Status                 string
	ExitCode               *int32
	Seen                   int64 // beginning of the current state, or its first observation
	Started                int64 `json:",omitempty"` // identify the observed run after a helper restart
}

const (
	maxProjects = 10
	projectLife = 14 * 24 * time.Hour
)

// The order of files matters to Compose, but not to project identity.
// Running the same files with many different -p values costs one slot.
func (p project) key() string {
	files := slices.Clone(p.Files)
	slices.Sort(files)
	return p.Engine + "\x00" + strings.Join(files, "\x00")
}

func (p project) groupID() string { return "compose/" + p.Name }

func (h *History) forget(group string) bool {
	before := len(h.Projects)
	h.Projects = slices.DeleteFunc(h.Projects, func(p project) bool { return p.groupID() == group })
	return len(h.Projects) != before
}

func (c container) composed() bool {
	return !c.OneOff && composeName.MatchString(c.Project) && composeName.MatchString(c.Service)
}

func (c container) nodeID() string {
	if c.composed() {
		return "compose/" + c.Project + "/" + c.Service
	}
	return "container/" + c.ID
}

// dockerPart overlays the live containers on the current declarations. When
// no container is left, only declarations we can still find may survive.
func (h *History) dockerPart(cfg Config, e engineUpdate, canStart bool, now time.Time) part {
	sources := &fleetgrpc.AppSources{
		Engine: e.Engine, User: e.User, Socket: e.Socket, Detail: e.Detail,
		OtherContainers: e.Other, FinishedContainers: e.Finished,
	}
	out := part{Sources: sources, Targets: make(map[string]target)}
	if e.Engine != "shared" && e.Engine != "own" {
		return out
	}
	root := ""
	if cfg.Host || e.Engine == "shared" || cfg.Socket != "" {
		root = cfg.Workspace
		if root == "" {
			root = "."
		}
	}
	projects := make(map[string][]container)
	for _, c := range e.Containers {
		if !c.composed() {
			c.Node = proto.CloneOf(c.Node)
			c.Node.Id, c.Node.Group = c.nodeID(), "containers"
			c.Target.Key = logKey(c)
			out.Nodes = append(out.Nodes, c.Node)
			out.Targets[c.Node.Id] = c.Target
			continue
		}
		projects[c.Project] = append(projects[c.Project], c)
	}
	if len(out.Nodes) != 0 {
		out.Groups = append(out.Groups, &fleetgrpc.AppGroup{Id: "containers", Name: "Containers", Kind: "containers"})
	}

	// Recheck existence and membership even for projects that are down.
	// A malformed file during an edit keeps the last good service list.
	old := make(map[string]project)
	for _, p := range h.Projects {
		if p.Engine != e.ID || cfg.Host && p.Name != e.SelfProject {
			continue
		}
		p.refresh(root)
		if len(p.Files) > 0 {
			old[p.key()] = p
		}
	}
	next := make(map[string]project)
	active := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		containers := projects[name]
		// Newest first also selects the right project files during a recreate.
		slices.SortStableFunc(containers, func(a, b container) int { return b.Started.Compare(a.Started) })
		p := project{Engine: e.ID, Name: name, Services: make(map[string]serviceRecord)}
		for _, c := range containers {
			if !c.AutoRemove && len(c.Files) != 0 {
				p.Dir, p.Files = c.Dir, c.Files
				if !p.refresh(root) {
					if prev, ok := old[p.key()]; ok {
						p.Services = maps.Clone(prev.Services)
					}
				}
				if len(p.Files) != 0 {
					if !filepath.IsAbs(p.Dir) || plainText(p.Dir) != p.Dir || root != "" && !dockerUnder(p.Dir, root) {
						p.Dir = filepath.Dir(p.Files[0])
					}
					break
				}
			}
		}
		key := p.key()
		if prev, ok := old[key]; ok {
			if prev.Name == name {
				p.LastRun = prev.LastRun
			}
			p.inherit(prev)
		}
		p.addTo(&out, containers, e, root, cfg.Workspace, canStart && !e.ambiguous, now)
		if len(p.Files) == 0 || len(p.Services) == 0 {
			continue
		}
		active[key] = true
		if prev, ok := next[key]; !ok || p.LastRun > prev.LastRun {
			next[key] = p
		}
	}
	for key, p := range old {
		if !active[key] && projects[p.Name] == nil && p.LastRun >= now.Add(-projectLife).UnixMilli() && len(p.Services) != 0 {
			next[key] = p
		}
	}
	h.Projects = slices.Collect(maps.Values(next))
	slices.SortFunc(h.Projects, func(a, b project) int {
		return cmp.Or(cmp.Compare(b.LastRun, a.LastRun), strings.Compare(a.Name, b.Name))
	})
	h.Projects = h.Projects[:min(len(h.Projects), maxProjects)]
	if e.ambiguous {
		// A missing container may still be running in this checkout.
		// Keep its history until we can tell the two apart again.
		return out
	}
	seen := make(map[string]bool)
	for _, p := range h.Projects {
		if projects[p.Name] == nil && !seen[p.Name] {
			p.addTo(&out, nil, e, root, cfg.Workspace, canStart, now)
			seen[p.Name] = true
		}
	}
	return out
}

func (p *project) refresh(root string) bool {
	files, services, ok := declarations(root, p.Files)
	p.Files = files
	if !ok {
		return false
	}
	next := make(map[string]serviceRecord)
	for name, spec := range services {
		r := p.Services[name]
		if r.RunImage == "" && r.Kind != "" {
			r.RunImage = r.Spec.Image // history saved before RunImage
		}
		r.Spec = spec
		next[name] = r
	}
	p.Services = next
	return true
}

func (p *project) inherit(prev project) {
	for name, current := range p.Services {
		if last, ok := prev.Services[name]; ok {
			last.Spec = current.Spec
			p.Services[name] = last
		}
	}
}

func (p *project) location(workspace string) string {
	if len(p.Files) == 0 {
		return ""
	}
	// The first file is the base, the rest are overrides. A basename
	// alone can't distinguish projects outside the workspace.
	if rel, err := filepath.Rel(workspace, p.Files[0]); err == nil && filepath.IsLocal(rel) && workspace != "/" {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p.Files[0])
}

func (p *project) addTo(out *part, containers []container, e engineUpdate, root, workspace string, canStart bool, now time.Time) {
	byService := make(map[string][]container)
	deps := make(map[string]map[string]string)
	for name, r := range p.Services {
		byService[name] = nil
		deps[name] = r.Spec.Depends
	}
	for _, c := range containers {
		byService[c.Service] = append(byService[c.Service], c)
		if !c.AutoRemove {
			p.LastRun = max(p.LastRun, c.Started.UnixMilli())
			// The panel may open for the first time after a long-lived
			// service stopped. Its last activity was the end of that run.
			if c.Node.ExitCode != nil && !c.Started.IsZero() {
				p.LastRun = max(p.LastRun, c.Node.GetSince())
			}
			if isLive(c.Node) && p.LastRun < now.Add(-time.Hour).UnixMilli() {
				p.LastRun = now.UnixMilli()
			}
		}
		// Labels describe the file at creation time. Fall back to them
		// only for services without a readable declaration.
		if _, declared := p.Services[c.Service]; declared {
			continue
		}
		for raw := range strings.SplitSeq(c.Depends, ",") {
			name, other, _ := strings.Cut(raw, ":")
			if !composeName.MatchString(name) {
				continue
			}
			if deps[c.Service] == nil {
				deps[c.Service] = make(map[string]string)
			}
			deps[c.Service][name], _, _ = strings.Cut(other, ":")
		}
	}
	// A Compose devcontainer is the instance itself, never an application
	// the user can stop from inside it.
	if e.SelfProject == p.Name {
		delete(byService, e.SelfService)
	}
	if len(byService) == 0 {
		return
	}
	group := p.groupID()
	out.Groups = append(out.Groups, &fleetgrpc.AppGroup{
		Id: group, Name: p.Name, Kind: "compose", Where: p.location(workspace), CanForget: len(containers) == 0,
	})
	jobs := make(map[string]bool)
	hasDeps := make(map[string]bool)
	for from := range byService {
		for to, condition := range deps[from] {
			if _, ok := byService[to]; ok && from != to {
				hasDeps[from] = true
				jobs[to] = jobs[to] || condition == "service_completed_successfully"
				out.Edges = append(out.Edges, &fleetgrpc.AppEdge{Id: group + "/" + from + ">" + to, From: group + "/" + from, To: group + "/" + to, Source: "declared"})
			}
		}
	}
	for name, instances := range byService {
		id := group + "/" + name
		last, declared := p.Services[name]
		var n *fleetgrpc.AppNode
		if len(instances) != 0 {
			var t target
			n, t = replicas(instances, last.Spec.Replicas)
			out.Targets[id] = t
			if !isLive(n) && n.Kind == "service" && last.Kind == "worker" && last.Started == instances[0].Started.UnixNano() {
				n.Kind = "worker"
			}
			if jobs[name] && n.Status == "stopped" && n.ExitCode != nil && *n.ExitCode == 0 {
				n.Status, n.Reason, n.Cause = "completed", "", ""
			}
			if declared && !instances[0].AutoRemove && !instances[0].Started.IsZero() {
				if n.Since == nil && last.Started == instances[0].Started.UnixNano() && last.Status == n.Status && last.Seen > 0 {
					n.Since = proto.Int64(last.Seen)
				}
				last.Seen = cmp.Or(n.GetSince(), now.UnixMilli())
				last.Kind, last.Product, last.Runtime = n.Kind, n.Product, n.Runtime
				last.RunImage = n.Image
				last.Started = instances[0].Started.UnixNano()
				last.Status, last.ExitCode = n.Status, n.ExitCode
				p.Services[name] = last
			}
		} else {
			n = last.node()
			if last.Seen == 0 || last.Status != "" && last.Status != "stopped" {
				last.Seen = now.UnixMilli()
				if last.Status != "" {
					last.Status = "stopped"
				}
				p.Services[name] = last
			}
			n.Since = proto.Int64(last.Seen)
			// The host created the devcontainer project with its own overrides.
			// Replaying it from within the instance could recreate the instance.
			if canStart && len(p.Files) != 0 && p.Name != e.SelfProject {
				n.Actions = []string{"start"}
				out.Targets[id] = e.composeStart(root, p.Dir, p.Name, p.Files, name)
			}
		}
		if jobs[name] {
			n.Kind = "job"
		} else if hasDeps[name] && (n.Kind == "web" || n.Kind == "service" && webRuntime(n.Runtime)) {
			// nginx, httpd and Caddy can also serve standalone sites.
			// Recompute the role from the same edges the map shows.
			n.Kind = "proxy"
		}
		n.Id, n.Group, n.Name = id, group, name
		out.Nodes = append(out.Nodes, n)
	}
}

func (r serviceRecord) node() *fleetgrpc.AppNode {
	n := &fleetgrpc.AppNode{Image: r.Spec.Image, Ports: r.Spec.Ports, Kind: r.Kind, Product: r.Product, Runtime: r.Runtime, Status: "absent"}
	// An edited image may have a completely different program. The old
	// container still proves this service ran, but not what it runs next.
	if n.Kind == "" || r.RunImage != "" && n.Image != "" && r.RunImage != n.Image {
		match := identify(Facts{Image: n.Image})
		n.Kind, n.Product, n.Runtime = match.Kind, match.Product, match.Runtime
	}
	if r.Status != "" {
		n.Status, n.Reason, n.ExitCode = "stopped", "The container was removed", r.ExitCode
	} else if len(r.Spec.Profiles) != 0 {
		n.Reason = "Not started (profile " + strings.Join(r.Spec.Profiles, ", ") + ")"
	}
	return n
}
