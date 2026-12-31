package appview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/protobuf/proto"
)

// View is one immutable map shared by the viewers of an instance. Each
// viewer remembers the last view it sent. It can skip any number of updates
// and still produce the right delta, including removals.
type View struct {
	Groups  map[string]*fleetgrpc.AppGroup
	Nodes   map[string]*fleetgrpc.AppNode
	Edges   map[string]*fleetgrpc.AppEdge
	Sources *fleetgrpc.AppSources
}

func actionToken(fields ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Check both in fleetd and again at the source, where a new generation
// may already have replaced the one still visible to the viewer.
func (v *View) AllowsCommand(cmd Command) bool {
	switch cmd.Op {
	case "logs":
		return v.Allows("logs", cmd.Target)
	case "forward":
		if !v.Allows("forward", cmd.Target) {
			return false
		}
		n := v.Nodes[cmd.Target]
		return n.ActionToken != "" && cmd.ActionToken == n.ActionToken && cmd.Port > 0 && cmd.Port <= 65535 && slices.Contains(n.Forwardable, cmd.Port)
	case "action":
		if cmd.Action == "start-cluster" {
			c := v.cluster(cmd.Target)
			return c.GetCanStart() && !c.Starting && c.State == "off" && c.ActionToken != "" && c.ActionToken == cmd.ActionToken
		}
		if cmd.Action == "logs" || cmd.Action == "forward" || !v.Allows(cmd.Action, cmd.Target) {
			return false
		}
		n := v.Nodes[cmd.Target]
		if cmd.Action == "set-kind" {
			return n.ActionToken != "" && n.ActionToken == cmd.ActionToken
		}
		if cmd.ActionToken == "" && (cmd.Action == "start" || cmd.Action == "stop" || cmd.Action == "restart") {
			// Older Docker clients predate tokens. Docker still checks
			// the full ID and start time immediately before the action.
			kind := v.Groups[n.GetGroup()].GetKind()
			if kind == "compose" || kind == "containers" {
				return true
			}
		}
		return n.GetActionToken() == cmd.ActionToken
	}
	return false
}

func (v *View) cluster(name string) *fleetgrpc.AppCluster {
	if v != nil && v.Sources.GetHelper() == "ready" {
		for _, c := range v.Sources.Clusters {
			if c.Name == name {
				return c
			}
		}
	}
	return nil
}

func NewView(sources *fleetgrpc.AppSources) *View {
	return &View{
		Groups:  make(map[string]*fleetgrpc.AppGroup),
		Nodes:   make(map[string]*fleetgrpc.AppNode),
		Edges:   make(map[string]*fleetgrpc.AppEdge),
		Sources: sources,
	}
}

func (v *View) Clone() *View {
	return &View{Groups: maps.Clone(v.Groups), Nodes: maps.Clone(v.Nodes), Edges: maps.Clone(v.Edges), Sources: v.Sources}
}

// Apply builds the next view in a private copy until the last chunk arrives.
func (v *View) Apply(f *fleetgrpc.ApplicationFrame) {
	if f.Snapshot {
		*v = *NewView(nil)
	}
	for _, id := range f.RemovedGroups {
		delete(v.Groups, id)
	}
	for _, id := range f.RemovedNodes {
		delete(v.Nodes, id)
	}
	for _, id := range f.RemovedEdges {
		delete(v.Edges, id)
	}
	for _, g := range f.Groups {
		v.Groups[g.Id] = g
	}
	for _, n := range f.Nodes {
		v.Nodes[n.Id] = n
	}
	for _, e := range f.Edges {
		v.Edges[e.Id] = e
	}
	if f.Sources != nil {
		v.Sources = f.Sources
	}
}

func diff[T proto.Message](old, current map[string]T, put func(T), remove func(string)) {
	for _, id := range slices.Sorted(maps.Keys(current)) {
		if !proto.Equal(old[id], current[id]) {
			put(current[id])
		}
	}
	for _, id := range slices.Sorted(maps.Keys(old)) {
		if _, ok := current[id]; !ok {
			remove(id)
		}
	}
}

const frameBudget = 96 << 10

// JSON on the GUI bridge emits empty fields too. Charge a fixed overhead per
// object on top of its encoded fields and leave room for the outer envelope.
func encodedSize(v any) int {
	data, _ := json.Marshal(v)
	return len(data) + 384
}

// Frames returns a snapshot when previous is nil, otherwise just the changes.
func (v *View) Frames(previous *View) []*fleetgrpc.ApplicationFrame {
	f := &fleetgrpc.ApplicationFrame{Snapshot: previous == nil}
	if previous == nil {
		previous = NewView(nil)
	}
	var frames []*fleetgrpc.ApplicationFrame
	size := 0
	reserve := func(value any) {
		n := encodedSize(value)
		if size != 0 && size+n > frameBudget {
			f.More = true
			frames = append(frames, f)
			f, size = &fleetgrpc.ApplicationFrame{}, 0
		}
		size += n
	}
	if !proto.Equal(previous.Sources, v.Sources) {
		reserve(v.Sources)
		f.Sources = v.Sources
	}
	diff(previous.Groups, v.Groups, func(g *fleetgrpc.AppGroup) {
		reserve(g)
		f.Groups = append(f.Groups, g)
	}, func(id string) {
		reserve(id)
		f.RemovedGroups = append(f.RemovedGroups, id)
	})
	diff(previous.Nodes, v.Nodes, func(n *fleetgrpc.AppNode) {
		reserve(n)
		f.Nodes = append(f.Nodes, n)
	}, func(id string) {
		reserve(id)
		f.RemovedNodes = append(f.RemovedNodes, id)
	})
	diff(previous.Edges, v.Edges, func(e *fleetgrpc.AppEdge) {
		reserve(e)
		f.Edges = append(f.Edges, e)
	}, func(id string) {
		reserve(id)
		f.RemovedEdges = append(f.RemovedEdges, id)
	})
	if f.Snapshot || size > 0 {
		frames = append(frames, f)
	}
	return frames
}

// Only refer to a capability of a currently visible object. An arbitrary
// id supplied to an RPC must never become an engine path or a shell command.
func (v *View) Allows(action, id string) bool {
	if id == "" || v == nil || v.Sources.GetHelper() != "ready" {
		return false
	}
	switch action {
	case "start-file":
		for _, f := range v.Sources.Files {
			if f.Path == id && f.CanStart {
				return true
			}
		}
	case "forget":
		return v.Groups[id].GetCanForget()
	case "set-kind":
		return v.correctable(v.Nodes[id]) && slices.Contains(v.Nodes[id].Actions, action)
	case "start", "stop", "restart", "logs", "forward":
		return slices.Contains(v.Nodes[id].GetActions(), action)
	}
	return false
}

func (v *View) correctable(n *fleetgrpc.AppNode) bool {
	kind := v.Groups[n.GetGroup()].GetKind()
	return n != nil && (kind == "compose" || kind == "kubernetes")
}

// The daemon stores the choice. Even an absent Compose service or a
// scaled-down workload has a stable identity that can be corrected.
func (v *View) offerCorrections(targets map[string]target) {
	for id, n := range v.Nodes {
		if v.correctable(n) {
			n.Actions = append(n.Actions, "set-kind")
			if n.ActionToken == "" {
				n.ActionToken = actionToken(id, n.Image, targets[id].Key)
			}
		}
	}
}

// Keep application text intact apart from terminal escapes, invalid UTF-8
// and controls that could change how the rest of the output is displayed.
func plainText(text string) string {
	text = strings.ToValidUTF8(text, "\ufffd")
	if strings.ContainsRune(text, '\x1b') {
		text = ansi.Strip(text)
	}
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, text)
}

func display(s string) string {
	if len(s) > 8192 {
		s = s[:8192]
	}
	s = plainText(s)
	if len(s) > 1024 {
		s = strings.ToValidUTF8(s[:1024], "") + "…"
	}
	return s
}

// A single row must fit in a frame even if the image exposes all 65535 ports.
const maxNodePorts = 1024

func boundedNode(n *fleetgrpc.AppNode) *fleetgrpc.AppNode {
	n = proto.CloneOf(n)
	n.Name, n.Image = display(n.Name), display(n.Image)
	n.Cause, n.Reason = display(n.Cause), display(n.Reason)
	n.Ports = n.Ports[:min(len(n.Ports), maxNodePorts)]
	n.Published = n.Published[:min(len(n.Published), maxNodePorts)]
	n.Forwardable = n.Forwardable[:min(len(n.Forwardable), maxNodePorts)]
	return n
}

func (v *View) include(p part) {
	for _, g := range p.Groups {
		g = proto.CloneOf(g)
		g.Name, g.Where = display(g.Name), display(g.Where)
		v.Groups[g.Id] = g
	}
	for _, n := range p.Nodes {
		v.Nodes[n.Id] = boundedNode(n)
	}
	for _, e := range p.Edges {
		v.Edges[e.Id] = e
	}
}

// A paused container, stopped cluster or scaled-down controller may have
// no transition timestamp. Preserve the first observation across refreshes.
func (v *View) stateTimes(previous *View, now int64) {
	for id, n := range v.Nodes {
		if n.Since != nil {
			continue
		}
		if previous != nil {
			if before := previous.Nodes[id]; before != nil && before.Status == n.Status && before.Since != nil {
				n.Since = before.Since
				continue
			}
		}
		n.Since = proto.Int64(now)
	}
}

// Sources is replaced as a unit. Leave room for both the cluster chooser
// and workspace files, even in a very large checkout or kubeconfig.
func (v *View) setSources(engine, kube part, files []*fleetgrpc.AppComposeFile) {
	s := proto.CloneOf(engine.Sources)
	s.Helper = "ready"
	s.User, s.Socket, s.Detail = display(s.User), display(s.Socket), display(s.Detail)
	left := frameBudget / 3
	for _, c := range kube.Sources.GetClusters() {
		c = proto.CloneOf(c)
		c.Name, c.Detail = display(c.Name), display(c.Detail)
		left -= encodedSize(c)
		if left < 0 {
			s.Detail = "Only the first clusters are listed."
			break
		}
		s.Clusters = append(s.Clusters, c)
	}
	left = frameBudget / 3
	for _, f := range files {
		f = proto.CloneOf(f)
		f.Services = f.Services[:min(len(f.Services), 80)]
		left -= encodedSize(f)
		if left < 0 {
			s.Detail = "Only the first Compose files are listed."
			break
		}
		s.Files = append(s.Files, f)
	}
	v.Sources = s
}
