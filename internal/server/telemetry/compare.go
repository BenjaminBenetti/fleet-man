package telemetry

import (
	"cmp"
	"container/heap"
	"context"
	"hash/maphash"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

const (
	minExamples = 3
	maxRequests = 1024
	// At most two differences per outcome, with three short fields
	// each. Reserve room for JSON escaping in the containing page.
	comparisonBytes = 12 << 10
)

// Only the five displayed root operations need snapshots. Entry sizes
// include the cost of every span and attribute, even for one huge trace.
// Keep the newest whole requests and disclose when the window was cut.
type comparison struct {
	group   *fleetgrpc.AppTraceGroup
	rows    []request
	limited bool
}

type request struct {
	id       string
	duration int64
	failed   bool
	spans    []spanValues
}

type spanValues struct {
	node, caller, peer string
	attributes         map[string]string
}

// Comparisons use current start times. Avoid rebuilding pagination keys
// and checking historical positions on every heap comparison.
type comparisonWindow struct{ selection }

func (w comparisonWindow) Less(i, j int) bool { return newer(w.items[j], w.items[i]) }

// Keep one extra request to tell snapshot that the population was cut.
func (w *comparisonWindow) consider(e *entry) {
	if w.Len() <= maxRequests {
		w.items = append(w.items, e)
		if w.Len() == maxRequests+1 {
			heap.Init(w)
		}
	} else if newer(e, w.items[0]) {
		w.items[0] = e
		heap.Fix(w, 0)
	}
}

// OTLP display text can end at the 1024-byte boundary (rounded down
// to a whole rune) or be replaced by an ellipsis. Two operations can
// then share a displayed key without being valid controls for each other.
func cutOperationField(v string) bool {
	return v == "…" || len(v) >= 1024 && strings.HasSuffix(v, "…")
}

func (q *query) byRoot(ctx context.Context, rows []groupRow, controls []*entry) (*fleetgrpc.AppTraceGroups, error) {
	top, err := topGroups(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := new(fleetgrpc.AppTraceGroups)
	windows := make(map[traceRoot]*comparisonWindow, len(top))
	for _, g := range top {
		out.Groups = append(out.Groups, g.message())
		if q.page != nil {
			q.page.record(g.failure)
			q.page.record(g.slow)
		}
		if q.req.Cursor != "" || !q.req.ErrorsOnly && g.total < 2*minExamples ||
			cutOperationField(g.root.name) || cutOperationField(g.root.route) {
			continue
		}
		w := new(comparisonWindow)
		w.items = make([]*entry, 0, min(maxRequests+1, len(g.rows)))
		for _, row := range g.rows {
			w.consider(row.e)
		}
		windows[g.root] = w
	}
	if len(windows) == 0 {
		return out, nil
	}
	// With errors_only the successful controls don't affect the ranking
	// or the matching counts. Search just the selected operations.
	for _, e := range controls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if w := windows[e.trace.operation()]; w != nil && q.matchText(e.trace) {
			w.consider(e)
		}
	}
	for i, g := range top {
		if w := windows[g.root]; w != nil && w.Len() >= 2*minExamples {
			q.comparisons = append(q.comparisons, snapshot(out.Groups[i], w.items))
		}
	}
	return out, nil
}

func snapshot(g *fleetgrpc.AppTraceGroup, entries []*entry) comparison {
	slices.SortFunc(entries, func(a, b *entry) int {
		return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(b.seq, a.seq))
	})
	// Size the window first, so copying mutable endpoints needs one
	// backing array under the store lock even for thousands of traces.
	left, spans, n := 4<<20, 0, 0
	for _, e := range entries {
		left -= e.size
		if n == maxRequests || left < 0 {
			break
		}
		n++
		spans += len(e.trace.spans)
	}
	c := comparison{group: g, rows: make([]request, 0, n), limited: n < len(entries)}
	buf := make([]spanValues, spans)
	for _, e := range entries[:n] {
		t := e.trace
		r := request{id: t.id, failed: t.failed, duration: t.end - e.at, spans: buf[:0:len(t.spans)]}
		buf = buf[len(t.spans):]
		for _, sp := range t.spans {
			// Attributes are immutable, but late arrivals can change endpoints.
			s := sp.data
			r.spans = append(r.spans, spanValues{s.Node, s.GetCaller(), s.Peer, s.Attributes})
		}
		c.rows = append(c.rows, r)
	}
	return c
}

func (c comparison) compare(ctx context.Context, counts *comparisonCounts) error {
	out := &fleetgrpc.AppTraceComparison{Limited: c.limited}
	successes := make([]request, 0, len(c.rows))
	durations := make([]int64, 0, len(c.rows))
	for _, r := range c.rows {
		if !r.failed {
			successes = append(successes, r)
			durations = append(durations, r.duration)
		}
	}
	if len(c.rows)-len(successes) >= minExamples && len(successes) >= minExamples {
		out.Differences = counts.differences(ctx, c.rows, 0)
	}
	if at := slowThreshold(durations); at > 0 {
		out.Differences = append(out.Differences, counts.differences(ctx, successes, at)...)
	}
	if out.Limited || len(out.Differences) != 0 {
		c.group.Comparison = out
	}
	return ctx.Err()
}

// A slow group needs a distinct upper tail, not an arbitrary percentile.
// Take the largest gap that at least doubles latency, adds at least 10 ms
// and leaves several successes on both sides.
func slowThreshold(durations []int64) int64 {
	if len(durations) < 2*minExamples {
		return 0
	}
	slices.Sort(durations)
	var at, gap int64
	for i := (len(durations) + 1) / 2; i <= len(durations)-minExamples; i++ {
		lo, hi := durations[i-1], durations[i]
		if d := hi - lo; d >= lo && d >= int64(10*time.Millisecond) && d > gap {
			at, gap = hi, d
		}
	}
	return at
}

type feature struct{ kind, node, key, value string }

func (r request) features(yield func(feature) bool) {
	for _, s := range r.spans {
		for _, node := range []string{s.node, s.caller} {
			if node != "" && !yield(feature{kind: "service", value: node}) {
				return
			}
		}
		if s.peer != "" && !yield(feature{kind: "peer", node: s.node, value: s.peer}) {
			return
		}
		for k, v := range s.attributes {
			if !yield(feature{"attribute", s.node, k, v}) {
				return
			}
		}
	}
}

// Ignore per-request labels even when clocks or reused IDs happen to
// coincide. service.instance.id and replica names can span many requests.
func (f feature) comparable() bool {
	if f.value == "" || f.value == "…" || len(f.node) > 128 || len(f.key) > 64 || len(f.value) > 128 {
		return false
	}
	if f.kind != "attribute" {
		return true
	}
	// SDKs use both traceId and trace_id, and headers can use trace-id.
	k := strings.ToLower(f.key)
	for _, field := range []string{
		"request_id", "request.id", "request-id", "requestid",
		"trace_id", "trace.id", "trace-id", "traceid",
		"span_id", "span.id", "span-id", "spanid",
		"timestamp", "timeunixnano", "time_unix_nano", "duration", "latency",
	} {
		if strings.Contains(k, field) {
			return false
		}
	}
	for _, suffix := range []string{".time", "_time", "-time", "starttime", "endtime"} {
		if strings.HasSuffix(k, suffix) {
			return false
		}
	}
	return k != "" && k != "id" && k != "time"
}

type frequency struct {
	last, total, affected int
	example               string
}

// Reuse one table for every operation and outcome on the page. The
// counters are contiguous and none of them escape into the response.
type comparisonCounts struct {
	index   map[feature]int
	values  []frequency
	support []uint8
}

type difference struct {
	feature
	frequency
	score    float64
	priority int
}

// On high-cardinality traces, discard single-use labels before allocating
// a counter for each. Collisions can only admit extra candidates to the
// exact count. They cannot affect the numbers or exclude a repeated value.
func (c *comparisonCounts) repeatedValues(ctx context.Context, rows []request) func(feature) bool {
	seed := maphash.MakeSeed()
	bucket := func(f feature) uint16 { return uint16(maphash.Comparable(seed, f)) }
	if c.support == nil {
		c.support = make([]uint8, 1<<16)
	} else {
		clear(c.support)
	}
	support := c.support
	for _, r := range rows {
		if ctx.Err() != nil {
			break
		}
		for f := range r.features {
			i := bucket(f)
			support[i] = min(support[i]+1, minExamples)
		}
	}
	return func(f feature) bool { return support[bucket(f)] >= minExamples }
}

// Per-trace presence, so retries and propagated attributes never multiply
// the sample size. The slow comparison uses only successful requests.
func (c *comparisonCounts) differences(ctx context.Context, rows []request, slowAt int64) []*fleetgrpc.AppTraceDifference {
	if c.index == nil {
		c.index = make(map[feature]int)
	} else {
		clear(c.index)
	}
	c.values = c.values[:0]
	var repeated func(feature) bool
	controls := make([]request, 0, len(rows))
	for i, r := range rows {
		if ctx.Err() != nil {
			return nil
		}
		affected := r.failed || slowAt > 0 && r.duration >= slowAt
		if !affected {
			controls = append(controls, r)
		}
		for f := range r.features {
			idx, ok := c.index[f]
			if !ok {
				if len(c.index) == 512 && repeated == nil {
					repeated = c.repeatedValues(ctx, rows)
				}
				if repeated != nil && !repeated(f) || !f.comparable() {
					continue
				}
				idx = len(c.values)
				c.index[f] = idx
				c.values = append(c.values, frequency{last: -1})
			}
			n := &c.values[idx]
			if n.last == i {
				continue
			}
			n.last = i
			n.total++
			if affected {
				n.affected++
				if n.example == "" {
					n.example = r.id
				}
			}
		}
	}

	total, affected := len(rows), len(rows)-len(controls)
	tested := 0
	for _, n := range c.values {
		if n.total >= minExamples && total-n.total >= minExamples {
			tested++
		}
	}
	var best []difference
	for f, idx := range c.index {
		n := c.values[idx]
		other, otherAffected := total-n.total, affected-n.affected
		if n.affected < minExamples || other-otherAffected < minExamples {
			continue
		}
		// Require at least 20 percentage points. Compare the fractions
		// exactly before discounting coincidences (one-sided Fisher test).
		delta := n.affected*total - n.total*affected
		if 5*delta < n.total*other {
			continue
		}
		// Subtracting log binomials can round an adjusted probability
		// of exactly 5% upward. Allow for that error over at most 1024 rows.
		p := tailProbability(total, affected, n.total, n.affected) * float64(tested)
		if p > 0.05+1e-12 {
			continue
		}
		// Phi rewards both separation and coverage of the affected group.
		score := float64(delta) / math.Sqrt(float64(n.total*other)*float64(affected*(total-affected)))
		best = append(best, difference{f, n, score, f.priority()})
	}
	slices.SortFunc(best, func(a, b difference) int {
		// A status and error type can echo every failure, hiding both
		// leads when different subsets of requests fail. Keep them as
		// fallbacks after the other supported associations.
		if slowAt == 0 && a.priority != b.priority && (a.priority == symptom || b.priority == symptom) {
			return cmp.Compare(a.priority, b.priority)
		}
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.priority, b.priority),
			cmp.Compare(a.key, b.key), cmp.Compare(a.value, b.value), cmp.Compare(a.node, b.node))
	})
	var out []*fleetgrpc.AppTraceDifference
	var shared map[string]int
	for _, d := range best {
		// A propagated label is one lead. Equal version numbers on two
		// services are separate leads if they occur in different traces.
		first := best[0]
		if len(out) > 0 && d.kind == first.kind && d.key == first.key && d.value == first.value && d.total == first.total {
			if shared == nil {
				shared = first.sharedNodes(rows)
			}
			if shared[d.node] == d.total {
				continue
			}
		}
		item := &fleetgrpc.AppTraceDifference{
			Outcome: "failed", Kind: d.kind, Node: d.node, Attribute: d.key, Value: d.value,
			Affected: uint32(d.affected), Total: uint32(d.total), OthersAffected: uint32(affected - d.affected),
			OthersTotal: uint32(total - d.total), AffectedTraceId: d.example, OtherTraceId: d.without(controls),
		}
		if slowAt != 0 {
			item.Outcome, item.SlowAtMs = "slow", float64(slowAt)/1e6
		}
		out = append(out, item)
		if len(out) == 2 {
			break
		}
	}
	return out
}

func (r request) has(f feature) bool {
	for other := range r.features {
		if other == f {
			return true
		}
	}
	return false
}

// Check all matching nodes in one pass. Advance a node once per trace
// and only while it has matched every trace containing f so far.
func (f feature) sharedNodes(rows []request) map[string]int {
	shared := make(map[string]int)
	seen := 0
	for _, r := range rows {
		if !r.has(f) {
			continue
		}
		for other := range r.features {
			if other.kind == f.kind && other.key == f.key && other.value == f.value && shared[other.node] == seen {
				shared[other.node]++
			}
		}
		seen++
	}
	return shared
}

func (f feature) without(controls []request) string {
	for _, r := range controls {
		if !r.has(f) {
			return r.id
		}
	}
	return ""
}

const symptom = 3

// With identical rates prefer the request context over the symptom.
func (f feature) priority() int {
	switch f.kind {
	case "service":
		return 1
	case "peer":
		return 2
	}
	k := strings.ToLower(f.key)
	switch k {
	case "status", "status_code", "statuscode", "error", "http.status_code", "http.response.status_code", "rpc.grpc.status_code", "otel.status_code":
		return symptom
	}
	if strings.HasPrefix(k, "error.") || strings.HasPrefix(k, "exception.") {
		return symptom
	}
	return 0
}

// Probability of at least this many affected requests in a random subset
// of the same size. Start at the observed table and sum its upper tail.
func tailProbability(total, affected, size, hits int) float64 {
	choose := func(n, k int) float64 {
		a, _ := math.Lgamma(float64(n + 1))
		b, _ := math.Lgamma(float64(k + 1))
		c, _ := math.Lgamma(float64(n - k + 1))
		return a - b - c
	}
	p := math.Exp(choose(affected, hits) + choose(total-affected, size-hits) - choose(total, size))
	sum := p
	for i := hits; i < min(affected, size); i++ {
		p *= float64((affected-i)*(size-i)) / float64((i+1)*(total-affected-size+i+1))
		sum += p
	}
	return sum
}
