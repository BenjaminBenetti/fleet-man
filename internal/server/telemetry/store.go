// Package telemetry owns fleetd's per-instance application history. Nothing
// here depends on a watch, the GUI, the instance's filesystem or a database.
package telemetry

import (
	"cmp"
	"container/heap"
	"hash/maphash"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"google.golang.org/protobuf/proto"
)

const (
	DefaultBytes = 64 << 20
	recent       = 3 * time.Minute
)

type Store struct {
	mu                  sync.Mutex
	limit, used         int
	sequence            uint64
	cursorSeed          maphash.Seed
	history             byAge
	traces              map[string]*entry
	evicted             recentSpans
	seen                map[string]time.Time
	encrypted           time.Time
	missed, sampled     bool
	received, hasTraces bool
	stats               statistics
}

func New(limit int, now time.Time) *Store {
	// Reserve at most one eighth for retry detection after raw eviction.
	// Charge both hex ids (48 bytes), the queue and the map slot.
	const idBytes = 192
	ids := limit / (8 * idBytes)
	return &Store{cursorSeed: maphash.MakeSeed(), limit: limit - ids*idBytes, evicted: recentSpans{limit: ids},
		traces: make(map[string]*entry), seen: make(map[string]time.Time),
		stats: statistics{start: now, edges: make(map[pair]*series)}}
}

// A retry or a re-encoded export can follow the original by several
// batches. Retain only exact ids after a trace falls out of history.
type spanID struct{ trace, span string }
type recentSpans struct {
	limit, next int
	ids         []spanID
	seen        map[spanID]bool
}

func (r *recentSpans) remember(id spanID) {
	if r.limit == 0 {
		return
	}
	if r.seen == nil {
		r.seen = make(map[spanID]bool)
		r.ids = make([]spanID, 0, r.limit)
	}
	if len(r.ids) < r.limit {
		r.ids = append(r.ids, id)
	} else {
		delete(r.seen, r.ids[r.next])
		r.ids[r.next] = id
		r.next = (r.next + 1) % r.limit
	}
	r.seen[id] = true
}

// One heap entry per whole trace or log. A late, earlier root moves the
// complete trace toward the front of the eviction queue.
type entry struct {
	seq         uint64
	at          int64 // Unix ns
	index, size int
	trace       *trace
	log         *fleetgrpc.AppLogLine
}

type byAge []*entry

func (h byAge) Len() int { return len(h) }
func (h byAge) Less(i, j int) bool {
	return h[i].at < h[j].at || h[i].at == h[j].at && h[i].seq < h[j].seq
}
func (h byAge) Swap(i, j int) { h[i], h[j] = h[j], h[i]; h[i].index = i; h[j].index = j }
func (h *byAge) Push(x any)   { e := x.(*entry); e.index = len(*h); *h = append(*h, e) }
func (h *byAge) Pop() any {
	last := len(*h) - 1
	e := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	return e
}

type traceTimes struct {
	through uint64
	at, end int64
}

type trace struct {
	id       string
	end      int64
	root     *span
	failed   bool
	spans    map[string]*span
	waiting  map[string][]*span
	previous []traceTimes
}

type span struct {
	data   *fleetgrpc.AppSpan
	start  int64
	epoch  int64 // observation bucket, independent of SDK clock
	call   pair
	slot   int // position in the bucket while the trace is retained
	failed bool
}

func (s *Store) insert(e *entry) {
	s.sequence++
	e.seq = s.sequence
	s.used += e.size
	heap.Push(&s.history, e)
}

func (s *Store) trim() {
	for s.used > s.limit && len(s.history) > 0 {
		old := heap.Pop(&s.history).(*entry)
		if old.trace != nil {
			for id, sp := range old.trace.spans {
				s.stats.evict(sp)
				s.evicted.remember(spanID{old.trace.id, id})
			}
			delete(s.traces, old.trace.id)
		}
		s.used -= old.size
	}
}

// Add takes ownership of the decoded batch. Charge not just the payload
// bytes but the decoded objects, map slots, links and heap entries too.
// Add reports the first export and first trace so a newly collecting
// map can leave the waiting state without waiting for the next tick.
func (s *Store) Add(b appview.Batch, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !s.hasTraces && len(b.Spans) != 0 || !s.received && len(b.Logs) != 0
	s.missed = s.missed || b.Missed
	s.sampled = s.sampled || b.Sampled
	s.hasTraces = s.hasTraces || len(b.Spans) != 0
	s.received = s.received || s.hasTraces || len(b.Logs) != 0
	for _, item := range b.Spans {
		s.addSpan(item, now)
		s.trim()
	}
	for _, l := range b.Logs {
		s.observe(l.Node, now)
		s.log(l)
	}
	return first
}

func (s *Store) log(l *fleetgrpc.AppLogLine) {
	s.insert(&entry{at: l.Time * 1e6, log: l, size: 256 + proto.Size(l)})
	s.trim()
}

// Console output can be correlated to a trace and searched with OTLP
// logs. By itself it is not evidence of a working telemetry exporter.
func (s *Store) Console(lines []*fleetgrpc.AppLogLine, missed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.missed = s.missed || missed
	for _, l := range lines {
		s.log(l)
	}
}

func (s *Store) observe(node string, now time.Time) {
	if len(s.seen) < 4096 || !s.seen[node].IsZero() {
		s.seen[node] = now
	}
}

func (s *Store) Encrypted(now time.Time) {
	s.mu.Lock()
	s.encrypted = now
	s.mu.Unlock()
}

func (s *Store) addSpan(item appview.ObservedSpan, now time.Time) {
	p := item.Span
	if s.evicted.seen[spanID{item.TraceID, p.Id}] {
		return
	}
	e := s.traces[item.TraceID]
	if e == nil {
		e = &entry{at: item.Start, size: 512 + len(item.TraceID), trace: &trace{id: item.TraceID, spans: make(map[string]*span)}}
		s.traces[item.TraceID] = e
		s.insert(e)
	}
	t := e.trace
	if t.spans[p.Id] != nil {
		return
	} // retries, NAT, collector-to-collector hops
	s.observe(p.Node, now)
	// An earlier root or a longer child changes the list order. Keep at
	// most one prior sort key per retained span for in-flight cursors.
	if len(t.spans) > 0 && (item.Start < e.at || item.End > t.end) {
		t.previous = append(t.previous, traceTimes{s.sequence, e.at, t.end})
		s.sequence++
	}
	if item.Start < e.at {
		e.at = item.Start
		heap.Fix(&s.history, e.index)
	}
	t.end = max(t.end, item.End)
	t.failed = t.failed || p.Error != ""
	// The scoped route is useful only when the trace itself cannot tell
	// us who sent the call. Charge the caller to the history budget too.
	p.Caller = nil
	if (p.Kind == "server" || p.Kind == "consumer") && item.Caller != "" && item.Caller != p.Node &&
		(p.Parent == "" || p.Parent != p.Id && t.spans[p.Parent] == nil) {
		p.Caller = proto.String(item.Caller)
	}
	cost := 512 + proto.Size(p) + 96*len(p.Attributes)
	e.size += cost
	s.used += cost
	child := &span{data: p, start: item.Start, epoch: epoch(now), failed: p.Error != ""}
	t.spans[p.Id] = child
	// Prefer the actual root over a child that started earlier because
	// the two services' clocks differ.
	if r := t.root; r == nil || r.data.Parent != "" && p.Parent == "" ||
		(r.data.Parent == "") == (p.Parent == "") && item.Start < r.start {
		t.root = child
	}
	// Even a same-node parent supersedes the provisional callers. Free
	// those slots before charging the parent's own peer to the edge cap.
	waiting := t.waiting[p.Id]
	for _, other := range waiting {
		if other.data.Caller != nil {
			other.data.Caller = nil
			s.stats.clear(other)
		}
	}
	if p.Peer != "" {
		s.stats.set(child, p.Node, p.Peer, child.failed)
	}
	if p.Parent != "" {
		if parent := t.spans[p.Parent]; parent != nil {
			s.link(parent, child)
		} else {
			if t.waiting == nil {
				t.waiting = make(map[string][]*span)
			}
			t.waiting[p.Parent] = append(t.waiting[p.Parent], child)
		}
	}
	if p.Caller != nil {
		s.stats.set(child, p.GetCaller(), p.Node, child.failed)
	}
	for _, other := range waiting {
		s.link(child, other)
	}
	delete(t.waiting, p.Id)
}

// A client span and its downstream server span describe one call. Use
// the client's duration. The remote span gives a more reliable target than
// an address, and may be the only evidence that the call failed.
func (s *Store) link(parent, child *span) {
	p, c := parent.data, child.data
	if p.Kind == "producer" && c.Kind == "consumer" {
		// Each delivery has its own duration and outcome. The producer
		// may fan out, retry or even consume via the same broker. Never
		// turn the first consumer into a broker for its siblings.
		s.stats.set(child, cmp.Or(p.Peer, p.Node), c.Node, child.failed)
		return
	}
	if p.Node == c.Node {
		return
	}
	switch {
	case p.Kind == "client" || p.Kind == "producer" && (p.Peer == "" || p.Peer == c.Node):
		p.Peer = c.Node
		s.stats.set(parent, p.Node, c.Node, parent.failed || child.failed)
	case p.Kind == "producer":
		s.stats.set(child, p.Peer, c.Node, child.failed)
	case c.Kind == "server" || c.Kind == "consumer" || child.call == (pair{}):
		s.stats.set(child, p.Node, c.Node, child.failed)
	}
}
