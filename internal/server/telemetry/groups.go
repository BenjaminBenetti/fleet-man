package telemetry

import (
	"cmp"
	"context"
	"slices"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Build only when requested, during the query's existing scan. Late root
// spans and evictions are reflected in the next query without another index.
type traceRoot struct{ node, name, route string }

type groupRow struct {
	hash uint64
	e    *entry
}

type traceGroup struct {
	root                 traceRoot
	rows                 []groupRow
	total, failed        uint32
	minFailed, maxFailed int64
	minOK, maxOK         int64
	failure, slow        *entry
}

// Ignore trace IDs, timing and repeated retries when comparing failures.
// There is no need to compare more once two failures disagree.
type spanError struct{ node, peer, name, message string }

func (g *traceGroup) sameErrors() bool {
	// Reuse the first failure's set. Mark each error with the last
	// trace that reported it so retries count only once.
	seen := make(map[spanError]int)
	failed := 0
	for _, row := range g.rows {
		t := row.e.trace
		if !t.failed {
			continue
		}
		failed++
		distinct := 0
		for _, sp := range t.spans {
			s := sp.data
			if s.Error == "" {
				continue
			}
			key := spanError{s.Node, s.Peer, s.Name, s.Error}
			last := seen[key]
			if last == failed {
				continue
			}
			if last == 0 && failed > 1 {
				return false
			}
			seen[key] = failed
			distinct++
		}
		if distinct != len(seen) {
			return false
		}
	}
	return true
}

func (t *trace) operation() traceRoot {
	// Some HTTP servers use just the method for every root span.
	root := t.root.data
	return traceRoot{root.Node, root.Name, root.Attributes["http.route"]}
}

func (g *traceGroup) add(e *entry) {
	t := e.trace
	g.total++
	d := t.end - e.at
	if t.failed {
		g.failed++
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

func rootOrder(a, b traceRoot) int {
	if a.node != b.node {
		return cmp.Compare(a.node, b.node)
	}
	if a.name != b.name {
		return cmp.Compare(a.name, b.name)
	}
	return cmp.Compare(a.route, b.route)
}

func groupOrder(a, b traceGroup) int {
	if order := cmp.Or(cmp.Compare(b.failed, a.failed), cmp.Compare(b.maxOK, a.maxOK)); order != 0 {
		return order
	}
	return rootOrder(a.root, b.root)
}

// Group the matches without allocating an accumulator per distinct route.
// Keep the longest successful request visible even if five other operations failed.
func topGroups(ctx context.Context, rows []groupRow) ([]traceGroup, error) {
	// Sorting short keys avoids repeatedly walking long route names.
	slices.SortFunc(rows, func(a, b groupRow) int { return cmp.Compare(a.hash, b.hash) })
	var top []traceGroup
	var longest traceGroup
	for len(rows) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		g := traceGroup{root: rows[0].e.trace.operation()}
		// A hash only narrows the search. On a collision, leave other
		// operations in the slice to be counted separately.
		i := 0
		for j, r := range rows {
			if r.hash != rows[0].hash {
				break
			}
			if r.e.trace.operation() == g.root {
				g.add(r.e)
				rows[i], rows[j] = rows[j], rows[i]
				i++
			}
		}
		g.rows = rows[:i]
		rows = rows[i:]
		if g.slow != nil && (longest.slow == nil || g.maxOK > longest.maxOK || g.maxOK == longest.maxOK && groupOrder(g, longest) < 0) {
			longest = g
		}
		if len(top) == 5 && groupOrder(g, top[4]) >= 0 {
			continue
		}
		pos, _ := slices.BinarySearchFunc(top, g, groupOrder)
		top = slices.Insert(top, pos, g)
		top = top[:min(len(top), 5)]
	}
	if longest.slow != nil && !slices.ContainsFunc(top, func(g traceGroup) bool { return g.root == longest.root }) {
		top[len(top)-1] = longest
	}
	return top, nil
}

func (g *traceGroup) message() *fleetgrpc.AppTraceGroup {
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
		// Inspect error sets only for operations that will be shown.
		same := g.sameErrors()
		r.SameErrors = &same
	}
	if g.slow != nil {
		r.SlowestSuccess = g.slow.trace.id
	}
	return r
}
