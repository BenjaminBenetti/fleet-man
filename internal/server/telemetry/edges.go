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
	ms                     []float64
}
type statistics struct {
	start  time.Time
	edges  map[pair]*series
	missed bool
}

func (s *statistics) clear(sp *span) {
	series := s.edges[sp.call]
	sp.call = pair{}
	if series == nil {
		return
	}
	b := &series[sp.epoch%buckets]
	if b.epoch != sp.epoch || b.count == 0 {
		return
	}
	b.count--
	if sp.failed {
		b.failures--
	}
	if i := slices.Index(b.ms, sp.data.Duration); i >= 0 {
		b.ms = slices.Delete(b.ms, i, i+1)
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
	if len(b.ms) < maxLatencies {
		b.ms = append(b.ms, sp.data.Duration)
	} else if i := rand.Int64N(b.count); i < maxLatencies {
		b.ms[i] = sp.data.Duration
	}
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
			for _, v := range b.ms {
				ms = append(ms, latency{v, float64(b.count) / float64(len(b.ms))})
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

func (m Summary) applySources(s *fleetgrpc.AppSources) {
	if s.Telemetry == "off" {
		m.Off(s)
		return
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
}

func (m Summary) Apply(v *appview.View) {
	m.applySources(v.Sources)
	if v.Sources.Engine == "shared" {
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
		if v.Nodes[e.From] == nil {
			continue
		}
		if host, ok := strings.CutPrefix(e.To, appview.ExternalPrefix); ok {
			v.Nodes[e.To] = &fleetgrpc.AppNode{Id: e.To, Name: host, Kind: "external", Status: "running"}
		}
		if v.Nodes[e.To] == nil {
			continue
		}
		if id := current[pair{e.From, e.To}]; id != "" {
			e = proto.CloneOf(e)
			e.Id = id
		}
		v.Edges[e.Id] = e
	}
}
