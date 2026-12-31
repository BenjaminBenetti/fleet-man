package telemetry

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"google.golang.org/protobuf/proto"
)

// Keep a minute of counters independent of trace retention. Counts are
// exact. Bound latency storage even on an extremely busy or high-cardinality
// deployment, and say when percentiles use a sample.
const (
	buckets      = 12
	seconds      = 5
	maxEdges     = 512
	maxLatencies = 256
)

func epoch(t time.Time) int64 { return t.Unix() / seconds }

type pair struct{ from, to string }
type series [buckets]bucket
type bucket struct {
	epoch, count, failures int64
	live                   []*span // bounded by the history budget
	evicted                []float64
}
type statistics struct {
	start  time.Time
	edges  map[pair]*series
	missed bool
}

// A late parent can replace any retained measurement. Keep the live
// spans in random order so that a prefix is a uniform sample, even after
// removing calls. Deleting by duration from a reservoir could erase a
// different call or exhaust the sample while the edge was still active.
func (b *bucket) swap(i, j int) {
	b.live[i], b.live[j] = b.live[j], b.live[i]
	b.live[i].slot, b.live[j].slot = i, j
}

func (s *statistics) unlink(sp *span) *bucket {
	h := s.edges[sp.call]
	sp.call = pair{}
	if h == nil {
		return nil
	}
	b := &h[sp.epoch%buckets]
	if b.epoch != sp.epoch || sp.slot >= len(b.live) || b.live[sp.slot] != sp {
		return nil
	}
	last := len(b.live) - 1
	b.swap(sp.slot, last)
	b.live[last] = nil
	b.live = b.live[:last]
	if cap(b.live) > maxLatencies && last < cap(b.live)/4 {
		b.live = slices.Clone(b.live)
	}
	return b
}

func (s *statistics) clear(sp *span) {
	k := sp.call
	if b := s.unlink(sp); b != nil {
		b.count--
		if sp.failed {
			b.failures--
		}
		// Make room for the corrected call before the next snapshot.
		if b.count == 0 {
			h := s.edges[k]
			for i := range h {
				if h[i].count != 0 {
					return
				}
			}
			delete(s.edges, k)
		}
	}
}

// Evicted calls can no longer be corrected. Retain only a fixed-size
// reservoir of their durations and release all references to the span.
func (s *statistics) evict(sp *span) {
	b := s.unlink(sp)
	if b == nil {
		return
	}
	if len(b.evicted) < maxLatencies {
		b.evicted = append(b.evicted, sp.data.Duration)
	} else if i := rand.Int64N(b.count - int64(len(b.live))); i < maxLatencies {
		b.evicted[i] = sp.data.Duration
	}
}

func (s *statistics) set(sp *span, from, to string, failed bool) {
	if sp.epoch < 0 {
		return // the other end of this call arrived before collection stopped
	}
	k := pair{from, to}
	if k == sp.call && sp.failed == failed {
		return
	}
	if sp.call != (pair{}) {
		s.clear(sp)
	}
	if from == to || from == "" || to == "" {
		return
	}
	h := s.edges[k]
	if h == nil {
		if len(s.edges) >= maxEdges {
			s.missed = true
			return
		}
		h = &series{}
		s.edges[k] = h
	}
	b := &h[sp.epoch%buckets]
	if b.epoch > sp.epoch {
		return
	}
	if b.epoch != sp.epoch {
		*b = bucket{epoch: sp.epoch}
	}
	sp.call, sp.failed = k, failed
	b.count++
	if failed {
		b.failures++
	}
	b.live = append(b.live, sp)
	b.swap(len(b.live)-1, rand.IntN(len(b.live)))
}

// A sample represents count/len(ms) observations in its time bucket.
// Giving every bucket an equal vote would make one quiet second outweigh
// a burst of thousands of faster calls.
type latency struct {
	ms, weight float64
}

// Nearest rank, exact until a bucket exceeds its sampling budget.
func percentile(sorted []latency, count int64, p int) *float64 {
	if len(sorted) == 0 {
		return nil
	}
	rank := float64((count*int64(p) + 99) / 100)
	var seen float64
	for _, sample := range sorted {
		seen += sample.weight
		if seen >= rank {
			return proto.Float64(sample.ms)
		}
	}
	return proto.Float64(sorted[len(sorted)-1].ms)
}

func (s *statistics) snapshot(now time.Time) ([]*fleetgrpc.AppEdge, bool) {
	var edges []*fleetgrpc.AppEdge
	sampled := false
	// The oldest retained bucket starts on a five-second boundary.
	// Divide by its actual coverage, including a partial newest bucket.
	oldest := time.Unix((epoch(now)-buckets+1)*seconds, 0)
	window := max(1., min(now.Sub(oldest).Seconds(), now.Sub(s.start).Seconds()))
	var ms []latency
	for k, h := range s.edges {
		var count, failed int64
		future := false
		ms = ms[:0]
		for i := range h {
			b := &h[i]
			age := epoch(now) - b.epoch
			if age >= buckets || b.count == 0 {
				continue
			}
			if age < 0 {
				// A batch can win the lock after the snapshot timer fired.
				future = true
				continue
			}
			count += b.count
			failed += b.failures
			n := min(len(b.live), maxLatencies)
			for _, sp := range b.live[:n] {
				ms = append(ms, latency{sp.data.Duration, float64(len(b.live)) / float64(n)})
			}
			for _, v := range b.evicted {
				ms = append(ms, latency{v, float64(b.count-int64(len(b.live))) / float64(len(b.evicted))})
			}
		}
		if count == 0 {
			if !future {
				delete(s.edges, k)
			}
			continue
		}
		sampled = sampled || int64(len(ms)) < count
		slices.SortFunc(ms, func(a, b latency) int { return cmp.Compare(a.ms, b.ms) })
		edges = append(edges, &fleetgrpc.AppEdge{
			Id: k.from + ">" + k.to, From: k.from, To: k.to, Source: "traces",
			Rps: proto.Float64(float64(count) / window), Errors: proto.Float64(float64(failed) / float64(count)),
			P50: percentile(ms, count, 50), P95: percentile(ms, count, 95),
		})
	}
	return edges, sampled
}

// Summary is immutable after publication and cheap to overlay on new
// discovery frames. Neither map publication nor a viewer holds the store lock.
type Summary struct {
	active                     map[string]bool
	edges                      []*fleetgrpc.AppEdge
	encrypted, missed, sampled bool
	received, hasTraces        bool
}

func (s *Store) Summary(now time.Time) Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	edges, sampled := s.stats.snapshot(now)
	out := s.activity(now)
	out.edges, out.sampled = edges, out.sampled || sampled
	return out
}

func (s *Store) activity(now time.Time) Summary {
	out := Summary{active: make(map[string]bool), missed: s.missed || s.stats.missed, sampled: s.sampled,
		encrypted: now.Sub(s.encrypted) < recent, received: s.received, hasTraces: s.hasTraces}
	for id, last := range s.seen {
		if now.Sub(last) < recent {
			out.active[id] = true
		} else {
			delete(s.seen, id)
		}
	}
	return out
}

// UpdateSources includes exports since the last map tick without sorting
// every edge's latency samples again for each page of a log or trace query.
func (s *Store) UpdateSources(now time.Time, sources *fleetgrpc.AppSources) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activity(now).applySources(sources)
}

// Pause keeps the searchable history and the quality flags for that
// history. A late parent may still complete a trace after re-enabling, but
// it must not bring an old call back into the new rate window.
func (s *Store) Pause() Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.traces {
		for _, sp := range e.trace.spans {
			sp.call, sp.epoch = pair{}, -1
		}
	}
	clear(s.seen)
	s.encrypted = time.Time{}
	s.missed = s.missed || s.stats.missed
	s.stats = statistics{edges: make(map[pair]*series)}
	return Summary{received: s.received, hasTraces: s.hasTraces, missed: s.missed, sampled: s.sampled}
}

// Resume begins a fresh rate window, including quiet time before the first
// new call and excluding the interval when collection was disabled.
func (s *Store) Resume(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.start = now
}

func (m Summary) Off(s *fleetgrpc.AppSources) {
	s.Telemetry, s.StandIn = "off", ""
	if s.Engine == "shared" || s.TelemetryDetail != appview.InterruptedHandover {
		s.TelemetryDetail = ""
	}
	s.UnservedTarget, s.Waiting, s.HasTraces = nil, proto.Bool(false), proto.Bool(m.hasTraces)
	s.Sampled, s.Missed = m.sampled, m.missed
}

// Return whether the current source can support live activity on the map.
// Recent exports remain searchable during a disconnect.
func (m Summary) applySources(s *fleetgrpc.AppSources) bool {
	if s.Telemetry == "off" {
		m.Off(s)
		return false
	}
	s.HasTraces = proto.Bool(m.hasTraces)
	s.Waiting = proto.Bool(s.GetWaiting() && s.Helper == "ready" && s.StandIn != "" && !m.received && !m.encrypted)
	s.Sampled = s.Sampled || m.sampled
	s.Missed = s.Missed || m.missed
	switch {
	case s.Engine == "shared":
		// History from an earlier private engine is still searchable,
		// but it cannot establish current activity on the shared engine.
		s.Telemetry, s.TelemetryDetail = "none-seen", appview.SharedTelemetryDetail
		s.StandIn, s.Waiting, s.UnservedTarget = "", proto.Bool(false), nil
		return false
	case s.Engine == "none" || s.Engine == "denied" || s.Helper == "failed" || s.Helper == "starting":
		s.Telemetry, s.StandIn, s.Waiting, s.UnservedTarget = "none-seen", "", proto.Bool(false), nil
		return false
	case len(m.active) > 0:
		if (s.Telemetry == "encrypted" || m.encrypted) && s.TelemetryDetail == "" {
			s.TelemetryDetail = "Some telemetry is encrypted."
		}
		if s.Telemetry == "nothing-listening" && s.TelemetryDetail == "" {
			s.TelemetryDetail = "Some apps have no telemetry listener."
		}
		s.Telemetry = "receiving"
	case m.encrypted:
		s.Telemetry = "encrypted"
	case s.Telemetry == "":
		s.Telemetry = "none-seen"
	}
	return true
}

func (m Summary) Apply(v *appview.View) {
	if !m.applySources(v.Sources) {
		return
	}
	for id := range m.active {
		if n := v.Nodes[id]; n != nil {
			n = proto.CloneOf(n)
			n.Telemetry = proto.Bool(true)
			v.Nodes[id] = n
		}
	}
	if len(m.edges) == 0 {
		return
	}
	current := make(map[pair]string)
	for id, e := range v.Edges {
		current[pair{e.From, e.To}] = id
	}
	for _, e := range m.edges {
		if v.Nodes[e.From] == nil && v.Nodes[e.To] == nil {
			continue
		}
		// A delivery from an external broker may precede the publish
		// edge in this snapshot, or outlive it in the rate window.
		for _, id := range []string{e.From, e.To} {
			if host, ok := strings.CutPrefix(id, appview.ExternalPrefix); ok && v.Nodes[id] == nil {
				v.Nodes[id] = &fleetgrpc.AppNode{Id: id, Name: host, Kind: "external", Status: "running"}
			}
		}
		if v.Nodes[e.From] == nil || v.Nodes[e.To] == nil {
			continue
		}
		if id := current[pair{e.From, e.To}]; id != "" {
			e = proto.CloneOf(e)
			e.Id = id
		}
		v.Edges[e.Id] = e
	}
}
