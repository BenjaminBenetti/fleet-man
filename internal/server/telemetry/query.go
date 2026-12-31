package telemetry

import (
	"bytes"
	"cmp"
	"container/heap"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash/maphash"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

const pageBytes = 128 << 10

// Keyset pagination stays stable as other requests arrive or are evicted.
// Sequence breaks ties between log lines with identical timestamps. A
// trace-id lookup instead uses the start and id of the last span returned.
type cursor struct {
	Through   uint64 `json:"u,omitempty"`
	Duration  int64  `json:"d,omitempty"`
	Time      int64  `json:"t"`
	Sequence  uint64 `json:"s"`
	Span      string `json:"p,omitempty"`
	SpanCount int    `json:"n,omitempty"`
	Check     uint64 `json:"c,omitempty"`
}

// Catch a stale store, mixed filters or a damaged position without
// keeping per-viewer state or including the search text in the cursor.
func (q query) encode(seed maphash.Seed, k cursor) string {
	if k.Sequence == 0 {
		return ""
	}
	k.Check = 0
	position, _ := json.Marshal(k)
	r := proto.CloneOf(q.req)
	r.Cursor, r.Limit, r.PageBytes = string(position), 0, nil
	if r.Kind == "" {
		r.Kind = "traces"
	}
	r.Text, r.TraceId = q.text, strings.ToLower(r.TraceId)
	r.Nodes = slices.Sorted(maps.Keys(q.nodes))
	data, _ := proto.Marshal(r)
	k.Check = maphash.Bytes(seed, data)
	b, _ := json.Marshal(k)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (k cursor) compare(b cursor) int {
	return cmp.Or(cmp.Compare(k.Duration, b.Duration), cmp.Compare(k.Time, b.Time), cmp.Compare(k.Sequence, b.Sequence))
}

// Keep the order of the first page, even if late spans have since
// moved a trace across the cursor. Filters and totals still see live data.
func (h selection) key(e *entry) cursor {
	k := cursor{Time: e.at, Sequence: e.seq, Through: h.through}
	if t := e.trace; t != nil {
		end := t.end
		if v := t.previous; len(v) != 0 && v[len(v)-1].through >= h.through {
			i := sort.Search(len(v), func(i int) bool { return v[i].through >= h.through })
			k.Time, end = v[i].at, v[i].end
		}
		if h.slowest {
			k.Duration = end - k.Time
		}
	}
	return k
}

var levels = map[string]int{"": 0, "debug": 1, "info": 2, "warn": 3, "error": 4}

type query struct {
	req         *fleetgrpc.QueryApplicationTelemetryRequest
	text        string
	nodes       map[string]bool
	after       cursor
	comparisons []comparison
	page        *TracePage
}

// TracePage records positions for shortening a formatted trace list and
// the revisions of group examples. A subsequent lookup using the same
// page omits an example that changed while comparisons were being scored.
type TracePage struct {
	keys     []cursor
	q        query
	seed     maphash.Seed
	examples map[string]traceRevision
}

// Retained traces only grow. Even a retry within the original time
// range can change the outcome without changing the sort key.
type traceRevision struct {
	seq   uint64
	spans int
}

func (p *TracePage) record(e *entry) {
	if e != nil {
		if p.examples == nil {
			p.examples = make(map[string]traceRevision)
		}
		p.examples[e.trace.id] = traceRevision{e.seq, len(e.trace.spans)}
	}
}

// After returns the cursor for the first n traces of a longer page.
func (c *TracePage) After(n int) string {
	if n < 1 || n > len(c.keys) {
		return ""
	}
	return c.q.encode(c.seed, c.keys[n-1])
}

func newQuery(req *fleetgrpc.QueryApplicationTelemetryRequest) (query, error) {
	q := query{req: req}
	switch {
	case req.Kind != "" && req.Kind != "traces" && req.Kind != "logs":
		return q, errors.New("Choose traces or logs.")
	case req.Level != "" && req.Kind != "logs":
		return q, errors.New("Level applies only to logs.")
	case req.Level != "" && levels[req.Level] == 0:
		return q, errors.New("Use debug, info, warn or error for the log level.")
	case req.Slowest && req.Kind == "logs":
		return q, errors.New("Slowest applies only to traces.")
	case req.GetRouteOnly() && req.Kind == "logs":
		return q, errors.New("Route applies only to traces.")
	case req.GetGroupByRoot() && (req.Kind == "logs" || req.TraceId != ""):
		return q, errors.New("Grouping applies only to trace searches.")
	case req.Since < 0 || req.Until < 0:
		return q, errors.New("Since and until must be non-negative Unix milliseconds.")
	case req.Since > req.Until && req.Until != 0:
		return q, errors.New("Since cannot be later than until.")
	case len(req.Text) > 4096:
		return q, errors.New("Search text is limited to 4096 bytes.")
	case len(req.Nodes) > 256:
		return q, errors.New("Select at most 256 nodes.")
	}
	q.text = strings.ToLower(strings.TrimSpace(req.Text))
	q.nodes = make(map[string]bool, len(req.Nodes))
	for _, id := range req.Nodes {
		if len(id) > 1024 || strings.TrimSpace(id) == "" || strings.ContainsRune(id, 0) {
			return q, errors.New("Use a node id from the application map.")
		}
		q.nodes[id] = true
	}
	if req.Cursor != "" {
		if len(req.Cursor) > 256 {
			return q, errors.New("Invalid telemetry cursor.")
		}
		b, err := base64.RawURLEncoding.DecodeString(req.Cursor)
		if err != nil || json.Unmarshal(b, &q.after) != nil || q.after.Sequence == 0 || (q.after.Span != "") != q.oneTrace() {
			return q, errors.New("Invalid telemetry cursor.")
		}
	}
	return q, nil
}

func (q query) oneTrace() bool { return q.req.Kind != "logs" && q.req.TraceId != "" }

func (q query) inScope(e *entry) bool {
	r := q.req
	if (r.Kind == "logs") != (e.log != nil) || e.at/1e6 < r.Since || r.Until > 0 && e.at/1e6 >= r.Until {
		return false
	}
	if len(q.nodes) == 0 {
		return true
	}
	if e.log != nil {
		return q.nodes[e.log.Node]
	}
	for _, s := range e.trace.spans {
		sp := s.data
		if q.nodes[sp.Node] || sp.Peer != "" && q.nodes[sp.Peer] || sp.Caller != nil && q.nodes[sp.GetCaller()] {
			return true
		}
	}
	return false
}

func (q query) matchLog(l *fleetgrpc.AppLogLine) bool {
	r := q.req
	return (!r.ErrorsOnly || l.Level == "error") && levels[l.Level] >= levels[r.Level] &&
		(r.TraceId == "" || strings.EqualFold(l.TraceId, r.TraceId)) &&
		(q.text == "" || strings.Contains(strings.ToLower(l.Text), q.text))
}

func (q query) matchText(t *trace) bool {
	if q.text == "" || !q.req.GetRouteOnly() && strings.Contains(t.id, q.text) {
		return true
	}
	for _, s := range t.spans {
		sp := s.data
		route := sp.Attributes["http.route"]
		if strings.Contains(sp.Name, q.text) || strings.Contains(route, q.text) ||
			containsLower(route, q.text) || containsLower(sp.Name, q.text) {
			return true
		}
	}
	return false
}

// The query is already lowercase. Fold into scratch space for a displayed
// name or route instead of allocating a string per span under the lock.
func containsLower(text, lower string) bool {
	var buf [1024 + len("…")]byte
	b := buf[:0]
	for i := 0; i < len(text); {
		c := text[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			b = append(b, c)
			i++
		} else {
			r, n := utf8.DecodeRuneInString(text[i:])
			b = utf8.AppendRune(b, unicode.ToLower(r))
			i += n
		}
	}
	return bytes.Contains(b, []byte(lower))
}

// Keep one extra match to decide whether to issue a cursor. A query for
// ten lines should not sort or allocate a copy of the entire log history.
// This heap has its own order. Never change the eviction heap's indices.
type selection struct {
	items   []*entry
	slowest bool
	through uint64
}

func (h selection) Len() int { return len(h.items) }
func (h selection) Less(i, j int) bool {
	return h.key(h.items[i]).compare(h.key(h.items[j])) < 0
}
func (h selection) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *selection) Push(x any)   { h.items = append(h.items, x.(*entry)) }
func (h *selection) Pop() any {
	n := len(h.items) - 1
	e := h.items[n]
	h.items = h.items[:n]
	return e
}

// Query reads a single bounded page. A nil store validates the request
// before first open. No returned message aliases writable
// state, including the peer of a client that might still gain a child.
func (s *Store) Query(ctx context.Context, req *fleetgrpc.QueryApplicationTelemetryRequest) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
	return s.QueryPage(ctx, req, nil)
}

// QueryPage can record a list page or look up one of its unchanged examples.
func (s *Store) QueryPage(ctx context.Context, req *fleetgrpc.QueryApplicationTelemetryRequest, page *TracePage) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
	q, err := newQuery(req)
	if err != nil {
		return nil, err
	}
	if req.Cursor != "" && (s == nil || req.Cursor != q.encode(s.cursorSeed, q.after)) {
		return nil, errors.New("Invalid or expired telemetry cursor. Run the query again.")
	}
	if s == nil {
		return &fleetgrpc.QueryApplicationTelemetryReply{}, ctx.Err()
	}
	if page != nil {
		if !q.oneTrace() {
			*page = TracePage{q: q, seed: s.cursorSeed}
			page.q.req = proto.CloneOf(req)
		}
		q.page = page
	}
	s.mu.Lock()
	out, err := s.page(ctx, &q)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// Score the snapshots without holding up ingestion or other readers.
	var counts comparisonCounts
	for _, c := range q.comparisons {
		if err := c.compare(ctx, &counts); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) page(ctx context.Context, q *query) (*fleetgrpc.QueryApplicationTelemetryReply, error) {
	req := q.req
	out := &fleetgrpc.QueryApplicationTelemetryReply{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	budget := pageBytes
	if requested := req.GetPageBytes(); requested > 0 {
		budget = int(min(requested, pageBytes))
	}
	if q.oneTrace() {
		e := s.traces[strings.ToLower(req.TraceId)]
		if p := q.page; p != nil && e != nil {
			if p.seed != s.cursorSeed || p.examples[e.trace.id] != (traceRevision{e.seq, len(e.trace.spans)}) {
				return out, nil
			}
		}
		if q.after.Sequence != 0 && (e == nil || q.after.Sequence != e.seq || q.after.SpanCount != len(e.trace.spans)) {
			return nil, errors.New("The trace changed or expired. Query it again without a cursor.")
		}
		if e != nil && q.inScope(e) && (!req.ErrorsOnly || e.trace.failed) && q.matchText(e.trace) {
			t, _, next := e.page(budget, req.Limit, q.after)
			out.Traces = []*fleetgrpc.AppTrace{t}
			out.NextCursor = q.encode(s.cursorSeed, next)
		}
		return out, nil
	}
	limit := int(min(1000, req.Limit))
	if limit == 0 {
		limit = 100
	}
	best := selection{slowest: req.Slowest, through: cmp.Or(q.after.Through, s.sequence), items: make([]*entry, 0, min(len(s.history), limit+1))}
	var total, failed, matching, matchingFailed uint32
	var groups []groupRow
	var controls []*entry
	if req.GetGroupByRoot() && req.ErrorsOnly && req.Cursor == "" {
		controls = make([]*entry, 0, len(s.traces))
	}
	// Most recent entries tend to be near the back of the eviction heap.
	for _, e := range slices.Backward(s.history) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Count whole traces before the cursor and heap can exclude them.
		// Logs have no totals and can skip text filtering outside this page.
		if e.trace != nil {
			if !q.inScope(e) {
				continue
			}
			total++
			if e.trace.failed {
				failed++
			}
			if req.ErrorsOnly && !e.trace.failed {
				// A control cannot put its operation on the page. Defer
				// its text filter until we know which operations did.
				if controls != nil {
					controls = append(controls, e)
				}
				continue
			}
			if !q.matchText(e.trace) {
				continue
			}
			if req.GetGroupByRoot() {
				if groups == nil {
					groups = make([]groupRow, 0, len(s.traces))
				}
				groups = append(groups, groupRow{maphash.Comparable(s.cursorSeed, e.trace.operation()), e})
			}
			matching++
			if e.trace.failed {
				matchingFailed++
			}
		}
		if e.seq > best.through || q.after.Sequence != 0 && best.key(e).compare(q.after) >= 0 {
			continue
		}
		if best.Len() > limit && best.key(e).compare(best.key(best.items[0])) <= 0 {
			continue
		}
		if e.log != nil && (!q.inScope(e) || !q.matchLog(e.log)) {
			continue
		}
		if best.Len() <= limit {
			heap.Push(&best, e)
		} else {
			best.items[0] = e
			heap.Fix(&best, 0)
		}
	}
	if req.Kind != "logs" {
		out.TotalTraces, out.FailedTraces = &total, &failed
		out.MatchingTraces, out.MatchingFailedTraces = &matching, &matchingFailed
		if req.GetGroupByRoot() {
			var err error
			out.ByRoot, err = q.byRoot(ctx, groups, controls)
			if err != nil {
				return nil, err
			}
			budget = max(1, budget-jsonSize(out.ByRoot)-len(q.comparisons)*comparisonBytes)
		}
	}
	matched := best.items
	slices.SortFunc(matched, func(a, b *entry) int { return best.key(b).compare(best.key(a)) })
	left := budget
	var last *entry
	for i, e := range matched {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i >= limit || left <= 0 {
			break
		}
		if e.log != nil {
			size := jsonSize(e.log)
			if size > left && i > 0 {
				break
			}
			out.Lines = append(out.Lines, proto.CloneOf(e.log))
			left -= size
		} else {
			t, size, _ := e.page(left, 0, cursor{})
			if i > 0 && (t.MoreSpans || size > left) {
				break
			}
			out.Traces = append(out.Traces, t)
			if q.page != nil {
				q.page.keys = append(q.page.keys, best.key(e))
			}
			left -= size
		}
		last = e
	}
	if last != nil && last != matched[len(matched)-1] {
		out.NextCursor = q.encode(s.cursorSeed, best.key(last))
	}
	return out, nil
}

// Include slack for default fields written by the GUI's protojson bridge.
func jsonSize(value any) int {
	b, _ := json.Marshal(value)
	return len(b) + 192
}

func (e *entry) page(budget int, limit uint32, after cursor) (*fleetgrpc.AppTrace, int, cursor) {
	t := e.trace
	out := &fleetgrpc.AppTrace{Id: t.id, Name: t.root.data.Name, Time: e.at / 1e6, Duration: float64(t.end-e.at) / 1e6, Error: t.failed}
	size := jsonSize(out)
	spans := slices.Collect(maps.Values(t.spans))
	slices.SortFunc(spans, func(a, b *span) int {
		return cmp.Or(cmp.Compare(a.start, b.start), strings.Compare(a.data.Id, b.data.Id))
	})
	var last *span
	for _, s := range spans {
		if after.Span != "" && (s.start < after.Time || s.start == after.Time && s.data.Id <= after.Span) {
			continue
		}
		data := proto.CloneOf(s.data)
		data.Start = float64(s.start-e.at) / 1e6
		cost := jsonSize(data)
		if last != nil && (size+cost > budget || limit > 0 && uint32(len(out.Spans)) >= limit) {
			out.MoreSpans = true
			return out, size, cursor{Sequence: e.seq, Time: last.start, Span: last.data.Id, SpanCount: len(t.spans)}
		}
		size += cost
		out.Spans = append(out.Spans, data)
		last = s
	}
	return out, size, cursor{}
}
