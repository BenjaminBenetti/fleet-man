package telemetry

import (
	"cmp"
	"maps"
	"slices"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Build only when requested, during the query's existing scan. Late root
// spans and evictions are reflected in the next query without another index.
type traceRoot struct{ node, name, route string }
type traceGroups map[traceRoot]*traceGroup

type traceGroup struct {
	root                 traceRoot
	total, failed        uint32
	minFailed, maxFailed int64
	minOK, maxOK         int64
	failure, slow        *entry
	errors               map[spanError]bool
	mixed                bool
	rows                 []*entry // comparison population, including successful controls
}

// Ignore trace IDs, timing and repeated retries when comparing failures.
// There is no need to compare more once two failures disagree.
type spanError struct{ node, peer, name, message string }

func reportedErrors(t *trace) map[spanError]bool {
	out := make(map[spanError]bool)
	for _, sp := range t.spans {
		if s := sp.data; s.Error != "" {
			out[spanError{s.Node, s.Peer, s.Name, s.Error}] = true
		}
	}
	return out
}

func (groups traceGroups) add(e *entry, include, compare bool) {
	t := e.trace
	// Some HTTP servers use just the method for every root span.
	root := t.root.data
	key := traceRoot{root.Node, root.Name, root.Attributes["http.route"]}
	g := groups[key]
	if g == nil {
		g = &traceGroup{root: key}
		groups[key] = g
	}
	if compare {
		g.rows = append(g.rows, e)
	}
	if !include {
		return
	}
	g.total++
	d := t.end - e.at
	if t.failed {
		g.failed++
		if g.failure != nil && !g.mixed {
			if g.errors == nil {
				g.errors = reportedErrors(g.failure.trace)
			}
			if !maps.Equal(g.errors, reportedErrors(t)) {
				g.mixed, g.errors = true, nil
			}
		}
		if g.failure == nil || d < g.minFailed {
			g.minFailed = d
		}
		g.maxFailed = max(g.maxFailed, d)
		if g.failure == nil || newer(e, g.failure) {
			g.failure = e
		}
	} else {
		if g.slow == nil || d < g.minOK {
			g.minOK = d
		}
		if g.slow == nil || d > g.maxOK || d == g.maxOK && newer(e, g.slow) {
			g.slow, g.maxOK = e, d
		}
	}
}

func newer(a, b *entry) bool {
	return a.at > b.at || a.at == b.at && a.seq > b.seq
}

func groupOrder(a, b *traceGroup) int {
	return cmp.Or(cmp.Compare(b.failed, a.failed), cmp.Compare(b.maxOK, a.maxOK),
		cmp.Compare(a.root.node, b.root.node), cmp.Compare(a.root.name, b.root.name), cmp.Compare(a.root.route, b.root.route))
}

// Keep the longest successful request visible even if five other operations
// failed. No sorting or materialization of the entire set of groups.
func (groups traceGroups) top() []*fleetgrpc.AppTraceGroup {
	var top []*traceGroup
	var slow *traceGroup
	for _, g := range groups {
		if g.total == 0 {
			continue // only controls for an errors-only query
		}
		if g.slow != nil && (slow == nil || g.maxOK > slow.maxOK || g.maxOK == slow.maxOK && groupOrder(g, slow) < 0) {
			slow = g
		}
		pos, _ := slices.BinarySearchFunc(top, g, groupOrder)
		if pos < 5 {
			top = slices.Insert(top, pos, g)
			top = top[:min(len(top), 5)]
		}
	}
	if slow != nil && !slices.Contains(top, slow) {
		top[len(top)-1] = slow
	}
	out := make([]*fleetgrpc.AppTraceGroup, 0, len(top))
	for _, g := range top {
		r := &fleetgrpc.AppTraceGroup{Node: g.root.node, Name: g.root.name, Total: g.total, Failed: g.failed,
			MinFailedMs: float64(g.minFailed) / 1e6, MaxFailedMs: float64(g.maxFailed) / 1e6,
			MinSuccessMs: float64(g.minOK) / 1e6, MaxSuccessMs: float64(g.maxOK) / 1e6}
		if route := g.root.route; route != "" {
			r.Route = &route
		}
		if g.failure != nil {
			r.LatestFailure = g.failure.trace.id
		}
		if g.failed > 1 {
			same := !g.mixed
			r.SameErrors = &same
		}
		if g.slow != nil {
			r.SlowestSuccess = g.slow.trace.id
		}
		out = append(out, r)
	}
	return out
}
