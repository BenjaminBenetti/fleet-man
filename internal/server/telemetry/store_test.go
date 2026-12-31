package telemetry

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"google.golang.org/protobuf/proto"
)

var now = time.Unix(1800000000, 0)

func observed(id, spanID, parent, node, peer string, start, duration int64, failed bool) appview.ObservedSpan {
	p := &fleetgrpc.AppSpan{Id: spanID, Node: node, Kind: "client", Name: "GET /items", Parent: parent, Peer: peer, Duration: float64(duration)}
	if failed {
		p.Error = "Unreachable"
	}
	return appview.ObservedSpan{TraceID: id, Start: start * 1e6, End: (start + duration) * 1e6, Span: p}
}

func read(t *testing.T, s *Store, r *fleetgrpc.QueryApplicationTelemetryRequest) *fleetgrpc.QueryApplicationTelemetryReply {
	t.Helper()
	out, err := s.Query(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSpanJoinAndDedup(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		s := New(DefaultBytes, now)
		parent := observed("abc", "rpc", "", "api", "external/proxy.example", 1000, 12, false)
		child := observed("abc", "remote", "rpc", "worker", "", 1002, 10, true)
		child.Span.Kind = "server"
		child.Caller = "api"
		items := []appview.ObservedSpan{parent, child}
		if reverse {
			slices.Reverse(items)
		}
		for _, item := range items {
			s.Add(appview.Batch{Spans: []appview.ObservedSpan{item, item}}, now)
		}
		m := s.Summary(now.Add(time.Second * 10))
		if len(m.edges) != 1 {
			t.Fatalf("double-count: %v", m.edges)
		}
		e := m.edges[0]
		if e.From != "api" || e.To != "worker" || e.GetRps() != 0.1 || e.GetP95() != 12 || e.GetErrors() != 1 {
			t.Errorf("wrong call: %v", e)
		}
		result := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "abc"})
		tr := result.Traces[0]
		if tr.Name != "GET /items" || tr.Time != 1000 || tr.Duration != 12 || !tr.Error || len(tr.Spans) != 2 || tr.Spans[0].Peer != "worker" || tr.Spans[1].Start != 2 {
			t.Errorf("bad trace: %v", tr)
		}
	}
}

func TestCallerQueryAndLateParent(t *testing.T) {
	for _, node := range []string{"worker", "client"} {
		s := New(DefaultBytes, now)
		child := observed("t", "server", "parent", "worker", "", 1002, 10, true)
		child.Span.Kind, child.Caller = "server", "router"
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{child}}, now)
		filter := &fleetgrpc.QueryApplicationTelemetryRequest{Nodes: []string{"router"}}
		before := read(t, s, filter)
		if len(before.Traces) != 1 || before.Traces[0].Spans[0].GetCaller() != "router" {
			t.Fatal("absent parent hid a measured caller", before)
		}
		parent := observed("t", "parent", "", node, "", 1000, 12, false)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{parent}}, now)
		if len(read(t, s, filter).Traces) != 0 || before.Traces[0].Spans[0].GetCaller() != "router" {
			t.Fatal("stale caller or changed previous page")
		}
		after := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "t", Nodes: []string{node}})
		if len(after.Traces) != 1 || after.Traces[0].Spans[1].Caller != nil {
			t.Fatal("observed parent did not win", after)
		}
		edges := s.Summary(now).edges
		if node == "worker" && len(edges) != 0 || node == "client" && (len(edges) != 1 || edges[0].From != "client") {
			t.Fatal("stale edge", edges)
		}
	}
}

func TestFirstListenAndTraceArrival(t *testing.T) {
	s := New(1400, now)
	check := func(at time.Time, waiting, hasTraces bool, state string) {
		t.Helper()
		src := &fleetgrpc.AppSources{Helper: "ready", StandIn: "otel:4317", Waiting: proto.Bool(true)}
		s.UpdateSources(at, src)
		if src.Waiting == nil || src.GetWaiting() != waiting || src.HasTraces == nil || src.GetHasTraces() != hasTraces || src.Telemetry != state {
			t.Fatalf("waiting=%v traces=%v state=%s, got %v", waiting, hasTraces, state, src)
		}
	}
	check(now, true, false, "none-seen")
	s.Console([]*fleetgrpc.AppLogLine{{Node: "api", Text: "started"}}, false)
	check(now, true, false, "none-seen")
	s.Add(appview.Batch{Logs: []*fleetgrpc.AppLogLine{{Node: "api", Text: "exported"}}}, now)
	check(now, false, false, "receiving")
	check(now.Add(4*time.Minute), false, false, "none-seen")
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("t", "root", "", "api", "", 1, 3, false)}}, now)
	check(now, false, true, "receiving")
	s.Console([]*fleetgrpc.AppLogLine{{Time: 2, Text: strings.Repeat("a", 1200)}}, false)
	if len(s.traces) != 0 {
		t.Fatal("trace not evicted")
	}
	check(now.Add(4*time.Minute), false, true, "none-seen")
}

func TestByteEvictionAndEdgeWindow(t *testing.T) {
	s := New(3300, now)
	for _, item := range []appview.ObservedSpan{
		observed("first", "one", "", "a", "b", 1000, 1, false),
		observed("last", "three", "", "a", "b", 3000, 100, true),
		observed("first", "two", "one", "a", "b", 1001, 2, false),
		observed("middle", "four", "", "a", "b", 2000, 3, false),
	} {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
		if s.used > s.limit {
			t.Fatalf("used %d > %d", s.used, s.limit)
		}
	}
	if s.traces["first"] != nil || s.traces["middle"] == nil || s.traces["last"] == nil {
		t.Fatalf("retained %v", s.traces)
	}
	edge := s.Summary(now.Add(time.Second * 20)).edges[0]
	if edge.GetRps() != .2 || edge.GetErrors() != .25 || edge.GetP50() != 2 || edge.GetP95() != 100 {
		t.Errorf("eviction changed edge: %v", edge)
	}
	if len(s.Summary(now.Add(time.Minute)).edges) > 0 {
		t.Error("stale edges")
	}
	s.Add(appview.Batch{Logs: []*fleetgrpc.AppLogLine{{Time: 9000, Text: strings.Repeat("x", 4096)}}}, now)
	if s.used != 0 || len(s.history) != 0 {
		t.Error("oversize log exceeded bound")
	}
}

func TestPauseKeepsHistoryWithoutReplayingMeasurements(t *testing.T) {
	s := New(DefaultBytes, now)
	old := observed("old", "rpc", "", "api", "external/proxy.example", 1000, 12, false)
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{old}, Sampled: true, Missed: true}, now)
	s.Encrypted(now)
	src := &fleetgrpc.AppSources{Helper: "ready", StandIn: "otel:4317", UnservedTarget: proto.String("localhost:4317")}
	s.Pause().Off(src)
	s.UpdateSources(now, src)
	if src.Telemetry != "off" || !src.GetHasTraces() || src.StandIn != "" || src.UnservedTarget != nil || !src.Missed || !src.Sampled {
		t.Fatal("lost history flags or stale state", src)
	}
	if m := s.Summary(now); len(m.edges) != 0 || len(m.active) != 0 || m.encrypted {
		t.Fatal("reported old activity", m)
	}
	restarted := now.Add(30 * time.Second)
	s.Resume(restarted)
	child := observed("old", "child", "rpc", "db", "", 1003, 6, false)
	child.Span.Kind = "server"
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{child}}, restarted)
	if len(s.Summary(restarted).edges) != 0 {
		t.Fatal("late server replayed an old client call")
	}
	later := restarted.Add(10 * time.Second)
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("new", "rpc", "", "api", "db", 3000, 4, true)}}, later)
	if edges := s.Summary(later).edges; len(edges) != 1 || edges[0].GetRps() != .1 || edges[0].GetP95() != 4 {
		t.Fatal("mixed rate windows", edges)
	}
	if r := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{}); len(r.Traces) != 2 || len(r.Traces[1].Spans) != 2 {
		t.Fatal("lost old history or late child", r)
	}
}

func TestDelayedSnapshot(t *testing.T) {
	s := New(DefaultBytes, now)
	tick := now.Add(seconds * time.Second)
	item := observed("trace", "call", "", "api", "db", 123, 5, true)
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, tick)
	if len(s.Summary(tick.Add(-time.Millisecond)).edges) != 0 {
		t.Fatal("included next bucket")
	}
	if got := s.Summary(tick).edges; len(got) != 1 || got[0].GetErrors() != 1 {
		t.Fatal("delayed snapshot deleted next bucket")
	}
}

func TestRetryAfterEviction(t *testing.T) {
	s := New(4096, now)
	for i := range 12 {
		item := observed(fmt.Sprint(i), "span", "", "api", "db", int64(i+1), 10, false)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
	}
	if len(s.evicted.ids) != s.evicted.limit || len(s.evicted.seen) != s.evicted.limit || s.evicted.limit == 0 {
		t.Fatal("recent span ids must be bounded")
	}
	for _, key := range s.evicted.ids {
		if s.traces[key.trace] != nil {
			t.Fatal("expected evicted trace")
		}
		// A forwarding collector can repack the record and send it
		// again, with a different resource and transport identity.
		item := observed(key.trace, key.span, "", "forwarder", "db", 40, 42, true)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
		if s.traces[key.trace] != nil {
			t.Fatal("retry brought back an evicted span")
		}
	}
	m := s.Summary(now.Add(10 * time.Second))
	if len(m.edges) != 1 || m.edges[0].GetRps() != 1.2 || m.active["forwarder"] {
		t.Fatalf("counted a retry as a new call: %+v", m)
	}
}

func TestNearestRank(t *testing.T) {
	var v []latency
	for i := 1; i <= 100; i++ {
		v = append(v, latency{float64(i), 1})
	}
	if *percentile(v, 100, 50) != 50 || *percentile(v, 100, 95) != 95 || percentile(nil, 0, 95) != nil || *percentile(v[:3], 3, 50) != 2 {
		t.Fatal("wrong nearest rank")
	}
	s := New(DefaultBytes, now)
	for i := 0; i < 1000; i++ {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(fmt.Sprint(i), "a", "", "from", "to", 1, 3, false)}}, now)
	}
	m := s.Summary(now.Add(12 * time.Second))
	if !m.sampled || len(m.edges) != 1 || math.Abs(m.edges[0].GetRps()-1000./12) > 1e-10 || m.edges[0].GetP95() != 3 {
		t.Fatalf("wrong sampled edge: %v", m.edges)
	}
}

func TestBucketWeights(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 10000 {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(fmt.Sprint(i), "call", "", "a", "b", 10, 3, false)}}, now.Add(5*time.Second))
	}
	for i := range 400 {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(fmt.Sprint(10000+i), "call", "", "a", "b", 20, 150, false)}}, now.Add(10*time.Second))
	}
	m := s.Summary(now.Add(time.Minute))
	if len(m.edges) != 1 || !m.sampled || m.edges[0].GetP95() != 3 || m.edges[0].GetP50() != 3 || m.edges[0].GetRps() != 10400./55 {
		t.Fatalf("unequal bucket rates distorted the summary: %v", m.edges)
	}
}

func TestQuery(t *testing.T) {
	s := New(DefaultBytes, now)
	for i, id := range []string{"a", "b", "c", "d"} {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(id, "s", "", "api", "db", int64(10+i), int64(4-i), i%2 == 1)},
			Logs: []*fleetgrpc.AppLogLine{{Node: "api", Level: []string{"debug", "info", "warn", "error"}[i], Time: 15, TraceId: id, Text: "Log " + id}}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{Nodes: []string{"db"}, Text: "ITems", Limit: 2}
	a := read(t, s, q)
	if len(a.Traces) != 2 || a.Traces[0].Id != "d" || a.NextCursor == "" || a.GetTotalTraces() != 4 || a.GetFailedTraces() != 2 || a.GetMatchingTraces() != 4 {
		t.Fatal(a)
	}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("e", "q", "", "api", "db", 99, 1, false)}}, now)
	q.Cursor = a.NextCursor
	b := read(t, s, q)
	if len(b.Traces) != 2 || b.Traces[0].Id != "b" || b.Traces[1].Id != "a" || b.NextCursor != "" ||
		b.GetTotalTraces() != 5 || b.GetMatchingTraces() != 5 || b.GetFailedTraces() != 2 {
		t.Fatal(b)
	}
	q = &fleetgrpc.QueryApplicationTelemetryRequest{ErrorsOnly: true, Slowest: true, Since: 11, Until: 14}
	c := read(t, s, q)
	if len(c.Traces) != 2 || c.Traces[0].Id != "b" || c.Traces[1].Id != "d" ||
		c.GetTotalTraces() != 3 || c.GetFailedTraces() != 2 || c.GetMatchingTraces() != 2 {
		t.Fatal(c)
	}
	q = &fleetgrpc.QueryApplicationTelemetryRequest{Kind: "logs", Level: "warn", Limit: 1, Nodes: []string{"another", "api"}}
	first := read(t, s, q)
	q.Cursor = first.NextCursor
	second := read(t, s, q)
	if len(first.Lines) != 1 || len(second.Lines) != 1 || first.Lines[0].TraceId != "d" || second.Lines[0].TraceId != "c" || second.NextCursor != "" {
		t.Fatalf("pagination: %v %v", first, second)
	}
	logs := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{Kind: "logs", TraceId: "a", Text: "LOG A"})
	if len(logs.Lines) != 1 || logs.Lines[0].TraceId != "a" || logs.TotalTraces != nil || logs.FailedTraces != nil || logs.MatchingTraces != nil {
		t.Fatal(logs)
	}
	for _, invalid := range []*fleetgrpc.QueryApplicationTelemetryRequest{{Cursor: "broken"}, {Kind: "metrics"}, {Since: 4, Until: 3}, {Level: "unknown"}} {
		if _, err := s.Query(t.Context(), invalid); err == nil {
			t.Error("ignored invalid query")
		}
	}
}

func TestTraceListCounts(t *testing.T) {
	s := New(DefaultBytes, now)
	root := observed("a", "a", "", "db", "", 11, 4, false)
	root.Span.Kind, root.Caller = "server", "web"
	child := observed("a", "b", "a", "db", "api", 12, 2, true)
	child.Span.Attributes = map[string]string{"http.route": "/order/:id"}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{
		root, child, child,
		observed("b", "b", "", "web", "api", 12, 2, false),
		observed("c", "c", "", "api", "web", 13, 1, true),
		observed("d", "d", "", "api", "db", 14, 1, true),
		observed("e", "e", "", "web", "db", 15, 1, true),
	}}, now)
	req := &fleetgrpc.QueryApplicationTelemetryRequest{Nodes: []string{"web"}, Until: 15, ErrorsOnly: true, Text: "ORDER", Limit: 1}
	if r := read(t, s, req); r.GetTotalTraces() != 3 || r.GetFailedTraces() != 2 || r.GetMatchingTraces() != 1 || len(r.Traces) != 1 || r.Traces[0].Id != "a" {
		t.Fatal("wrong counts for caller on the root and text on a child", r)
	}
	req.Text = "absent"
	if r := read(t, s, req); r.GetTotalTraces() != 3 || r.GetFailedTraces() != 2 || r.MatchingTraces == nil || r.GetMatchingTraces() != 0 || len(r.Traces) != 0 {
		t.Fatal("empty result lost counts", r)
	}
	req.Nodes = []string{"other"}
	if r := read(t, s, req); r.TotalTraces == nil || r.FailedTraces == nil || r.MatchingTraces == nil || r.GetTotalTraces() != 0 || r.GetFailedTraces() != 0 || r.GetMatchingTraces() != 0 {
		t.Fatal("empty scope lost zero counts", r)
	}
}

func TestLargeTrace(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 1000 {
		item := observed("long", fmt.Sprintf("%016x", i), "", "a", "", 1000, 7, false)
		item.Span.Attributes = map[string]string{"large": strings.Repeat("x", 600)}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
	}
	first := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{})
	if len(first.Traces) != 1 || !first.Traces[0].MoreSpans || first.GetTotalTraces() != 1 || first.GetMatchingTraces() != 1 {
		t.Fatal("missing continuation")
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "long"}
	seen := make(map[string]bool)
	for {
		page := read(t, s, q)
		if len(page.Traces) != 1 || proto.Size(page) > pageBytes || len(page.Traces[0].Spans) == 0 ||
			page.TotalTraces != nil || page.FailedTraces != nil || page.MatchingTraces != nil {
			t.Fatalf("bad page (%d bytes)", proto.Size(page))
		}
		for _, sp := range page.Traces[0].Spans {
			if seen[sp.Id] {
				t.Fatal("duplicate span")
			}
			seen[sp.Id] = true
		}
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	if len(seen) != 1000 {
		t.Errorf("returned %d spans", len(seen))
	}
}

func TestBoundedSelection(t *testing.T) {
	s := New(DefaultBytes, now)
	// Unordered batches, repeated timestamps and many pages of ties.
	for i := range 1003 {
		s.Add(appview.Batch{Logs: []*fleetgrpc.AppLogLine{{Time: int64(i * 279 % 57), Text: fmt.Sprint(i)}}}, now)
	}
	req := &fleetgrpc.QueryApplicationTelemetryRequest{Kind: "logs", Limit: 19}
	seen := make(map[string]bool)
	previous := int64(100)
	for {
		page := read(t, s, req)
		if len(page.Lines) == 0 || len(page.Lines) > 19 {
			t.Fatalf("page length %d", len(page.Lines))
		}
		for _, l := range page.Lines {
			if seen[l.Text] || l.Time > previous {
				t.Fatalf("duplicate or out-of-order result %v", l)
			}
			previous, seen[l.Text] = l.Time, true
		}
		if page.NextCursor == "" {
			break
		}
		req.Cursor = page.NextCursor
	}
	if len(seen) != 1003 {
		t.Fatalf("returned %d entries", len(seen))
	}
	for i, e := range s.history {
		if e.index != i {
			t.Fatal("corrupted the eviction heap")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Query(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "missing"}); err != context.Canceled {
		t.Fatal("ignored a cancelled lookup")
	}
}

func TestSnapshot(t *testing.T) {
	s := New(DefaultBytes, now)
	s.Encrypted(now)
	newView := func() *appview.View {
		v := appview.NewView(&fleetgrpc.AppSources{})
		for _, id := range []string{"a", "b"} {
			v.Nodes[id] = &fleetgrpc.AppNode{Id: id}
		}
		v.Edges["old"] = &fleetgrpc.AppEdge{Id: "old", From: "a", To: "b", Source: "sockets"}
		return v
	}
	v := newView()
	s.Summary(now).Apply(v)
	if v.Sources.Telemetry != "encrypted" || v.Edges["old"].Rps != nil {
		t.Fatalf("bad source %v", v)
	}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("t", "a", "", "a", "b", 1, 7, false)}, Missed: true, Sampled: true}, now)
	v = newView()
	s.Summary(now).Apply(v)
	if !v.Nodes["a"].GetTelemetry() || v.Nodes["b"].GetTelemetry() || v.Sources.Telemetry != "receiving" || !v.Sources.Sampled || !v.Sources.Missed || v.Sources.TelemetryDetail == "" ||
		len(v.Edges) != 1 || v.Edges["old"].Source != "traces" {
		t.Fatal("wrong overlay")
	}
	v = newView()
	s.Summary(now.Add(4 * time.Minute)).Apply(v)
	if v.Sources.Telemetry != "none-seen" || v.Nodes["a"].GetTelemetry() || v.Edges["old"].Source != "sockets" {
		t.Fatal("stale data")
	}
}

func TestMixedSources(t *testing.T) {
	m := Summary{active: map[string]bool{"api": true}}
	for _, src := range []*fleetgrpc.AppSources{
		{Telemetry: "nothing-listening"}, {Telemetry: "encrypted"},
	} {
		m.applySources(src)
		if src.Telemetry != "receiving" || src.TelemetryDetail == "" {
			t.Fatalf("missing context: %v", src)
		}
	}
	src := &fleetgrpc.AppSources{StandIn: "collector:4317"}
	m.applySources(src)
	if src.Telemetry != "receiving" || src.TelemetryDetail != "" {
		t.Fatal("warned for a healthy receiver", src)
	}
	src.TelemetryDetail = appview.InterruptedHandover
	m.applySources(src)
	m.Off(src)
	if src.TelemetryDetail != appview.InterruptedHandover {
		t.Fatal("hid an interrupted handover", src)
	}
}

func TestConcurrentRead(t *testing.T) {
	s := New(1<<16, now)
	var wg sync.WaitGroup
	for i := range 3 {
		wg.Go(func() {
			for j := range 100 {
				s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(fmt.Sprint(j), fmt.Sprint(i), "1", "a", "b", int64(j), 1, false)}}, now)
				page, err := s.Query(t.Context(), &fleetgrpc.QueryApplicationTelemetryRequest{Limit: 10})
				if err != nil {
					t.Error(err)
					return
				}
				if len(page.Traces) > 0 {
					page.Traces[0].Spans[0].Peer = "changed"
				}
				if slices.ContainsFunc(s.Summary(now).edges, func(e *fleetgrpc.AppEdge) bool { return e.To == "changed" }) {
					t.Error("shared mutable result")
				}
			}
		})
	}
	wg.Wait()
}

func TestMessageDeliveries(t *testing.T) {
	for _, broker := range []string{"", "queue"} {
		for _, reverse := range []bool{false, true} {
			s := New(DefaultBytes, now)
			send := observed("m", "send", "", "orders", broker, 1000, 3, false)
			send.Span.Kind = "producer"
			records := []appview.ObservedSpan{send}
			for i, node := range []string{"worker", "search", "worker", "orders"} {
				receive := observed("m", fmt.Sprint(i), "send", node, "", int64(1100+i*20), int64(i+10), i == 2)
				receive.Span.Kind = "consumer"
				records = append(records, receive)
			}
			if reverse {
				slices.Reverse(records)
			}
			for _, r := range records {
				s.Add(appview.Batch{Spans: []appview.ObservedSpan{r, r}}, now)
			}
			// Three remote deliveries, including a failed redelivery. A
			// known broker also delivers to the sender's own service.
			type calls struct{ count, failed, p50, p95 float64 }
			want := map[pair]calls{}
			from := "orders"
			if broker != "" {
				from = broker
				want[pair{"orders", broker}] = calls{1, 0, 3, 3}
				want[pair{broker, "orders"}] = calls{1, 0, 13, 13}
			}
			want[pair{from, "worker"}] = calls{2, .5, 10, 12}
			want[pair{from, "search"}] = calls{1, 0, 11, 11}
			got := map[pair]calls{}
			for _, e := range s.Summary(now.Add(10 * time.Second)).edges {
				got[pair{e.From, e.To}] = calls{10 * e.GetRps(), e.GetErrors(), e.GetP50(), e.GetP95()}
			}
			if !maps.Equal(got, want) || send.Span.Peer != broker {
				t.Errorf("broker=%q reverse=%v: got %v, want %v, peer=%q", broker, reverse, got, want, send.Span.Peer)
			}
		}
	}
}

func TestLateParentsDoNotEraseOtherLatencies(t *testing.T) {
	s := New(DefaultBytes, now)
	// A remote batch arrives first. Every observed server took the
	// same time, including one genuine root with no eventual parent.
	for i := 0; i <= 2*maxLatencies; i++ {
		a := observed(fmt.Sprint(i), "remote", "request", "api", "", 1001, 7, false)
		a.Span.Kind, a.Caller = "server", "proxy"
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{a}}, now)
	}
	if !s.Summary(now).sampled {
		t.Fatal("expected a sampled bucket")
	}
	for i := 0; i < 2*maxLatencies; i++ {
		p := observed(fmt.Sprint(i), "request", "", "frontend", "api", 1000, 11, false)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{p}}, now.Add(time.Second))
	}
	for _, e := range s.Summary(now.Add(5 * time.Second)).edges {
		if e.From == "proxy" {
			if e.GetRps() != .2 || e.GetP50() != 7 || e.GetP95() != 7 {
				t.Fatal("lost the remaining root", e)
			}
			return
		}
	}
	t.Fatal("lost original edge")
}

func TestRetiredBucketWithLateCalls(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 4 {
		item := observed(fmt.Sprint(i), "server", "unknown", "to", "", 1, 7, true)
		item.Span.Kind, item.Caller = "server", "from"
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
	}
	// A late caller resolution can recreate a series after its original
	// measurements have aged out. Old entries do not belong to that series.
	child := observed("other", "child", "parent", "to", "", 1, 8, false)
	child.Span.Kind = "server"
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{child}}, now)
	later := now.Add(2 * time.Minute)
	if len(s.Summary(later).edges) != 0 {
		t.Fatal("edge never aged out")
	}
	parent := observed("other", "parent", "", "from", "", 1, 3, false)
	parent.Span.Kind = "internal"
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{parent}}, later)
	for i := range 4 {
		item := observed(fmt.Sprint(i), "unknown", "", "to", "", 1, 3, false)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, later)
	}
	if len(s.Summary(later).edges) != 0 {
		t.Fatal("reactivated a stale measurement")
	}
}

func TestLatencySamplesReleaseEvictedSpans(t *testing.T) {
	s := New(64<<10, now)
	for i := range 10000 {
		item := observed(fmt.Sprint(i), "call", "", "api", "db", int64(i), 15, i%5 == 0)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{item}}, now)
	}
	m := s.Summary(now.Add(time.Second * 10))
	if !m.sampled || len(m.edges) != 1 || m.edges[0].GetP50() != 15 || m.edges[0].GetErrors() != .2 || m.edges[0].GetRps() != 1000 {
		t.Fatal("eviction changed the measured calls", m.edges)
	}
	b := s.stats.edges[pair{"api", "db"}][epoch(now)%buckets]
	if len(b.live) != len(s.traces) || len(b.evicted) != maxLatencies {
		t.Fatalf("retained %d live for %d traces, %d samples", len(b.live), len(s.traces), len(b.evicted))
	}
	for _, sp := range b.live[len(b.live):cap(b.live)] {
		if sp != nil {
			t.Fatal("retained an evicted span")
		}
	}
}

func TestSmallQueryPages(t *testing.T) {
	store := New(DefaultBytes, now)
	for i := range 5 {
		id := fmt.Sprint(i)
		store.Add(appview.Batch{
			Spans: []appview.ObservedSpan{observed("trace", id, "", "api", "", 123, 3, false)},
			Logs:  []*fleetgrpc.AppLogLine{{Time: 123, Text: id}},
		}, now)
	}
	for _, tc := range []struct {
		budget, limit uint32
		sizes         []int
	}{{1, 4, []int{1, 1, 1, 1, 1}}, {0, 2, []int{2, 2, 1}}, {1 << 20, 0, []int{5}}} {
		for _, kind := range []string{"traces", "logs"} {
			req := &fleetgrpc.QueryApplicationTelemetryRequest{Kind: kind, PageBytes: &tc.budget, Limit: tc.limit}
			if kind == "traces" {
				req.TraceId = "trace"
			}
			var ids []string
			for i, n := range tc.sizes {
				page := read(t, store, req)
				if (page.NextCursor == "") != (i == len(tc.sizes)-1) {
					t.Fatalf("%s page %d, bad cursor %q", kind, i, page.NextCursor)
				}
				req.Cursor = page.NextCursor
				var got []string
				if kind == "traces" {
					if len(page.Traces) != 1 || page.Traces[0].MoreSpans != (req.Cursor != "") {
						t.Fatal("incorrect span pagination", page)
					}
					for _, span := range page.Traces[0].Spans {
						got = append(got, span.Id)
					}
				} else {
					for _, line := range page.Lines {
						got = append(got, line.Text)
					}
				}
				if len(got) != n {
					t.Fatalf("page %d got %v, want %d rows", i, got, n)
				}
				ids = append(ids, got...)
			}
			if kind == "logs" {
				slices.Reverse(ids)
			}
			if strings.Join(ids, "") != "01234" {
				t.Fatalf("lost or duplicated %s: %v", kind, ids)
			}
		}
	}
}

func TestCursorBelongsToOneQueryAndHistory(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 4 {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(fmt.Sprint(i), "s", "", "api", "db", int64(10+i), 7, false)}}, now)
	}
	first := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{Limit: 1})
	if first.NextCursor == "" {
		t.Fatal("missing cursor")
	}
	for _, req := range []*fleetgrpc.QueryApplicationTelemetryRequest{
		{Kind: "logs"}, {Slowest: true}, {ErrorsOnly: true}, {Since: 1}, {Text: "get"}, {Nodes: []string{"api"}},
	} {
		req.Cursor = first.NextCursor
		if _, err := s.Query(t.Context(), req); err == nil || !strings.Contains(err.Error(), "cursor") {
			t.Errorf("wrong filters accepted: %v", req)
		}
	}
	same := &fleetgrpc.QueryApplicationTelemetryRequest{Kind: "traces", Limit: 2, Cursor: first.NextCursor}
	if got := read(t, s, same); len(got.Traces) != 2 {
		t.Error("same query with new page size", got)
	}
	for _, other := range []*Store{nil, New(DefaultBytes, now)} {
		if _, err := other.Query(t.Context(), same); err == nil || !strings.Contains(err.Error(), "cursor") {
			t.Error("cursor survived loss of history")
		}
	}
}

func TestTraceContinuationAfterLateRoot(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 500 {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("long", fmt.Sprintf("%016x", 1+i), "root", "api", "db", 100, 7, false)}}, now)
	}
	req := &fleetgrpc.QueryApplicationTelemetryRequest{TraceId: "long"}
	req.Cursor = read(t, s, req).NextCursor
	if req.Cursor == "" {
		t.Fatal("missing cursor")
	}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("long", "root", "", "api", "", 20, 100, false)}}, now)
	if _, err := s.Query(t.Context(), req); err == nil {
		t.Fatal("appended spans with incompatible start offsets")
	}
}

func TestTraceListPagingAcrossLateRoots(t *testing.T) {
	for _, slowest := range []bool{false, true} {
		s := New(DefaultBytes, now)
		for i, id := range []string{"third", "second", "first"} {
			s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed(id, "child", "parent", "api", "db", int64(100+10*i), int64(1+i), false)}}, now)
		}
		req := &fleetgrpc.QueryApplicationTelemetryRequest{Limit: 1, Slowest: slowest}
		var got []string
		for i := range 5 {
			out := read(t, s, req)
			if len(out.Traces) == 0 {
				break
			}
			got = append(got, out.Traces[0].Id)
			if out.NextCursor == "" {
				break
			}
			req.Cursor = out.NextCursor
			if i == 0 {
				// The first result moves behind both other traces by
				// timestamp. The third is now slowest by duration.
				s.Add(appview.Batch{Spans: []appview.ObservedSpan{
					observed("first", "parent", "", "api", "", 50, 80, false),
					observed("third", "parent", "", "api", "", 40, 200, false),
				}}, now)
			}
		}
		if !slices.Equal(got, []string{"first", "second", "third"}) {
			t.Errorf("slowest=%t: got %v", slowest, got)
		}
		fresh := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{Slowest: slowest})
		if slowest && fresh.Traces[0].Id != "third" || !slowest && fresh.Traces[0].Id != "second" {
			t.Errorf("stale order on a new search: %v", fresh)
		}
	}
}

func TestProvisionalEdgesReleaseCapacity(t *testing.T) {
	for _, peer := range []string{"", "app", "external/proxy.example"} {
		s := New(DefaultBytes, now)
		for i := range maxEdges {
			child := observed(fmt.Sprint(i), "response", "request", "app", "", 5, 2, false)
			child.Span.Kind, child.Caller = "server", fmt.Sprintf("proxy-%d", i)
			s.Add(appview.Batch{Spans: []appview.ObservedSpan{child}}, now)
		}
		for i := range maxEdges {
			parent := observed(fmt.Sprint(i), "request", "", "client", peer, 4, 3, false)
			s.Add(appview.Batch{Spans: []appview.ObservedSpan{parent}}, now)
		}
		m := s.Summary(now.Add(time.Second))
		if m.missed || len(m.edges) != 1 || m.edges[0].From != "client" || m.edges[0].GetRps() != maxEdges {
			t.Errorf("peer=%q lost calls: %v, missed %v", peer, m.edges, m.missed)
		}
	}
}

func TestExternalBrokerDeliveryBeforeProducer(t *testing.T) {
	broker := appview.ExternalPrefix + "broker.example"
	s := New(DefaultBytes, now)
	send := observed("1", "send", "", "api", broker, 1, 2, false)
	send.Span.Kind = "producer"
	receive := observed("1", "receive", "send", "worker", "", 5, 3, false)
	receive.Span.Kind = "consumer"
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{send, receive}}, now)
	m := s.Summary(now.Add(time.Second))
	if len(m.edges) != 2 {
		t.Fatal(m.edges)
	}
	if m.edges[0].From != broker {
		slices.Reverse(m.edges)
	}
	for range 2 {
		v := appview.NewView(&fleetgrpc.AppSources{})
		v.Nodes["api"], v.Nodes["worker"] = &fleetgrpc.AppNode{Id: "api"}, &fleetgrpc.AppNode{Id: "worker"}
		m.Apply(v)
		if len(v.Edges) != 2 || v.Nodes[broker] == nil {
			t.Errorf("missing external broker or delivery: %v", v.Edges)
		}
		slices.Reverse(m.edges)
	}
}

func TestTraceGroups(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 40 {
		sp := observed(fmt.Sprint(i), "s", "", "api", "db", int64(i), int64(i+1), i%3 == 0)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{sp}}, now)
	}
	for i := range 6 {
		sp := observed(fmt.Sprintf("other%d", i), "s", "", fmt.Sprint(i), "", 12, 1, true)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{sp}}, now)
	}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("slow", "s", "", "billing", "", 10, 2000, false)}}, now)
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}
	out := read(t, s, q)
	if len(out.GetByRoot().GetGroups()) != 5 || len(out.Traces) != 1 || out.NextCursor == "" || out.GetByRoot().GetGroups()[4].SlowestSuccess != "slow" ||
		out.GetMatchingFailedTraces() != 20 || out.GetMatchingTraces() != 47 {
		t.Fatal(out)
	}
	g := out.GetByRoot().GetGroups()[0]
	if g.Total != 40 || g.Failed != 14 || !g.GetSameErrors() || g.LatestFailure != "39" || g.SlowestSuccess != "38" ||
		g.MinFailedMs != 1 || g.MaxFailedMs != 40 || g.MinSuccessMs != 2 || g.MaxSuccessMs != 39 {
		t.Fatal(g)
	}
	q.Nodes, q.ErrorsOnly, q.Since = []string{"db"}, true, 38
	out = read(t, s, q)
	if len(out.GetByRoot().GetGroups()) != 1 || out.GetByRoot().GetGroups()[0].Total != 1 || out.GetByRoot().GetGroups()[0].SameErrors != nil ||
		out.GetByRoot().GetGroups()[0].SlowestSuccess != "" || out.GetMatchingFailedTraces() != 1 {
		t.Fatal(out)
	}
	q.Text = "other"
	if out = read(t, s, q); len(out.GetByRoot().GetGroups()) != 0 || out.GetMatchingFailedTraces() != 0 || out.GetFailedTraces() != 1 {
		t.Fatal(out)
	}
}

func TestTraceGroupComparesAllErrors(t *testing.T) {
	s := New(DefaultBytes, now)
	for _, id := range []string{"a", "b", "c"} {
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{
			observed(id, "a", "", "api", "billing", 10, 500, true),
			observed(id, "b", "a", "billing", "db", 12, 450, true),
		}}, now)
	}
	check := func(want bool) {
		t.Helper()
		out := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1})
		if same := out.ByRoot.Groups[0].SameErrors; same == nil || *same != want {
			t.Fatalf("want same errors %t: %v", want, out)
		}
	}
	check(true)
	// A retry reports the same error, then a late span ties a different
	// peer to just one request. Neither changes the root operation.
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("b", "c", "a", "billing", "db", 15, 5, true)}}, now)
	check(true)
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{observed("b", "d", "a", "billing", "other", 20, 5, true)}}, now)
	check(false)
}
