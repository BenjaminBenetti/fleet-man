package telemetry

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"google.golang.org/protobuf/proto"
)

func TestCompareFailuresAcrossPages(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 30 {
		bad := i%4 == 0
		id := fmt.Sprint(i)
		r := observed(id, "root", "", "web", "", int64(i), 20, bad)
		r.Span.Name = "checkout"
		if i >= 25 {
			r.Span.Name = "receipt"
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
		// Multiple spans in one request must only count once.
		for j := range 3 {
			child := observed(id, fmt.Sprint(j), "root", "tax", "", int64(i+1), 5, bad)
			market, status := "US", "200"
			if bad {
				market, status = "EU", "400"
			} else if i%4 == 1 {
				market = "APAC"
			}
			child.Span.Attributes = map[string]string{
				"market": market, "request.id": id, "order": id,
				"http.response.status_code": status, "timestamp": market,
			}
			s.Add(appview.Batch{Spans: []appview.ObservedSpan{child}}, now)
		}
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{
		GroupByRoot: proto.Bool(true), RouteOnly: proto.Bool(true), Text: "CHECK", Nodes: []string{"tax"},
		Since: 5, Until: 28, Limit: 1,
	}
	first := read(t, s, q)
	g := first.ByRoot.Groups[0]
	ds := g.GetComparison().GetDifferences()
	if g.Failed != 5 || g.Total != 20 || len(ds) != 2 {
		t.Fatal(g)
	}
	want := &fleetgrpc.AppTraceDifference{
		Outcome: "failed", Kind: "attribute", Node: "tax", Attribute: "market", Value: "EU",
		Affected: 5, Total: 5, OthersAffected: 0, OthersTotal: 15, AffectedTraceId: "24", OtherTraceId: "23",
	}
	if !proto.Equal(ds[0], want) || ds[1].Attribute != "http.response.status_code" {
		t.Fatal(ds)
	}
	// Results are caller-owned and successful controls still count with errors_only.
	ds[0].Value = "changed"
	q.ErrorsOnly = true
	q.Slowest = true
	first = read(t, s, q)
	g = first.ByRoot.Groups[0]
	if first.GetMatchingTraces() != 5 || g.Total != 5 || g.SlowestSuccess != "" || !proto.Equal(g.Comparison.Differences[0], want) {
		t.Fatal(first)
	}
	q.Cursor = first.NextCursor
	next := read(t, s, q)
	if q.Cursor == "" || next.ByRoot.Groups[0].Comparison != nil || first.Traces[0].Id == next.Traces[0].Id {
		t.Fatal(next)
	}
	q.Cursor, q.GroupByRoot = "", nil
	if out := read(t, s, q); out.ByRoot != nil {
		t.Fatal(out)
	}
}

func TestCompareSlowSuccesses(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 30 {
		r := observed(fmt.Sprint(i), "s", "", "api", "db", int64(i), 15, i >= 20)
		if i%4 == 0 || i >= 20 {
			r.Span.Peer = "exchange"
			r.End += int64(720+i) * 1e6
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	}
	out := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1})
	g := out.ByRoot.Groups[0]
	ds := g.GetComparison().GetDifferences()
	if len(ds) != 2 || ds[0].Outcome != "failed" || ds[0].Affected != 10 || ds[0].Total != 15 {
		t.Fatal(g)
	}
	want := &fleetgrpc.AppTraceDifference{
		Outcome: "slow", SlowAtMs: 735, Kind: "peer", Node: "api", Value: "exchange",
		Affected: 5, Total: 5, OthersTotal: 15, AffectedTraceId: "16", OtherTraceId: "19",
	}
	if !proto.Equal(ds[1], want) {
		t.Fatal(ds)
	}
}

func TestComparedValues(t *testing.T) {
	for _, tc := range []struct{ kind, key, value string }{
		{"service", "", "old-tax"}, {"peer", "", "old-tax"}, {"attribute", "service.version", "1.3"},
		{"attribute", "service.instance.id", "pod-14"}, {"attribute", "k8s.pod.name", "pod-14"},
		{"attribute", "rpc.grpc.status_code", "7"},
	} {
		t.Run(tc.kind+tc.key, func(t *testing.T) {
			var rows []request
			for i := range 20 {
				r := request{id: fmt.Sprint(i), failed: i < 5}
				sp := spanValues{node: "api"}
				if i < 5 {
					switch tc.kind {
					case "service":
						sp.node = tc.value
					case "peer":
						sp.peer = tc.value
					case "attribute":
						sp.attributes = map[string]string{tc.key: tc.value}
					}
				}
				r.spans = []spanValues{sp}
				rows = append(rows, r)
			}
			ds := new(comparisonCounts).differences(t.Context(), rows, 0)
			if len(ds) != 1 || ds[0].Kind != tc.kind || ds[0].Attribute != tc.key || ds[0].Value != tc.value {
				t.Fatal(ds)
			}
		})
	}
}

func TestComparisonRequiresEvidence(t *testing.T) {
	for _, tc := range []struct {
		n, failed, with, both int
		want                  bool
	}{
		{20, 2, 3, 2, false},  // too few failures
		{20, 5, 18, 5, false}, // too few controls
		{6, 3, 3, 2, false},
		{20, 10, 10, 5, false},      // equal rates
		{20, 10, 10, 7, false},      // large gap, weak evidence
		{1000, 100, 500, 80, false}, // small gap
		{20, 5, 6, 4, true},         // association need not be perfect
	} {
		var rows []request
		for i := range tc.n {
			r := request{id: fmt.Sprint(i), failed: i < tc.failed}
			attr := map[string]string{"random": r.id}
			if i < tc.both || i >= tc.failed && i < tc.failed+tc.with-tc.both {
				attr["region"] = "north"
			}
			if r.failed {
				attr["trace_id"], attr["start_time"], attr["duration_ms"] = "same", "same", "same"
				attr["traceId"], attr["span-id"], attr["parentSpanId"] = "unknown", "unknown", "unknown"
				attr["requestId"], attr["startTimeUnixNano"], attr["endTime"] = "unknown", "0", "0"
				attr["trace-id"], attr["start_time_unix_nano"] = "unknown", "0"
				attr["long"], attr["missing"] = strings.Repeat("x", 129), "…"
			}
			r.spans = []spanValues{{node: "app", attributes: attr}}
			rows = append(rows, r)
		}
		ds := new(comparisonCounts).differences(t.Context(), rows, 0)
		if (len(ds) > 0) != tc.want || tc.want && (len(ds) != 1 || ds[0].Attribute != "region" ||
			int(ds[0].OthersAffected) != tc.failed-tc.both || int(ds[0].OthersTotal) != tc.n-tc.with) {
			t.Errorf("%+v: %v", tc, ds)
		}
	}
	if p := tailProbability(20, 5, 5, 5); math.Abs(p-1.0/15504) > 1e-10 {
		t.Fatal(p)
	}
	for _, ms := range [][]int64{
		{1, 1, 1, 1, 2, 3, 500},   // one outlier
		{1, 1, 1, 3, 4, 4},        // tiny gap
		{40, 50, 60, 80, 90, 100}, // gradual
	} {
		for i := range ms {
			ms[i] *= 1e6
		}
		if at := slowThreshold(ms); at != 0 {
			t.Error("unexpected slow group", ms, at)
		}
	}
}

func TestComparisonLimitsAndRanking(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range maxRequests + 10 {
		r := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 1, i%4 == 0)
		r.Span.Attributes = make(map[string]string)
		// Three strong differences, two equally good. Keep just two and
		// rank the stronger signal first regardless of map iteration order.
		if r.Span.Error != "" {
			r.Span.Attributes["last"] = "strong"
		}
		if r.Span.Error != "" || i%16 == 1 {
			r.Span.Attributes["second"] = "weaker"
			r.Span.Attributes["first"] = "weaker"
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	}
	g := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}).ByRoot.Groups[0]
	ds := g.GetComparison().GetDifferences()
	if !g.GetComparison().GetLimited() || g.Total != maxRequests+10 || len(ds) != 2 ||
		ds[0].Attribute != "last" || ds[1].Attribute != "first" || ds[0].Total+ds[0].OthersTotal != maxRequests {
		t.Fatal(g)
	}
}

func TestComparisonKeepsHTTPRoutesSeparate(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 20 {
		bad := i%4 == 0
		route, market := "/items", "US"
		if bad {
			route, market = "/checkout", "EU"
		}
		r := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 1, bad)
		r.Span.Name = "POST"
		r.Span.Attributes = map[string]string{"http.route": route, "market": market}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	}
	out := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1})
	groups := out.GetByRoot().GetGroups()
	if len(groups) != 2 || groups[0].GetRoute() != "/checkout" || groups[0].Total != 5 || groups[0].Comparison != nil ||
		groups[1].GetRoute() != "/items" || groups[1].Total != 15 || groups[1].Comparison != nil {
		t.Fatal(groups)
	}
}

func TestRepeatedValuesAmongUniqueLabels(t *testing.T) {
	var rows []request
	for i := range 160 {
		attrs := make(map[string]string)
		for j := range 32 {
			attrs[fmt.Sprint("label", j)] = fmt.Sprint(i, "-", j)
		}
		// The useful value first appears well after the high-cardinality
		// filter starts. Its key also has many single-use values.
		if i >= 155 {
			attrs["label0"] = "cold"
		}
		rows = append(rows, request{id: fmt.Sprint(i), failed: i >= 155, spans: []spanValues{{node: "api", attributes: attrs}}})
	}
	for range 5 {
		ds := new(comparisonCounts).differences(t.Context(), rows, 0)
		if len(ds) != 1 || ds[0].Value != "cold" || ds[0].Affected != 5 || ds[0].Total != 5 || ds[0].OthersTotal != 155 {
			t.Fatal(ds)
		}
	}
}

func TestFailureSymptomsDoNotHideRequestContext(t *testing.T) {
	// No one label accounts for all the failures. Both failing cohorts
	// report the same HTTP status and error type.
	var rows []request
	for i := range 100 {
		a := map[string]string{"market": "US", "service.version": "1"}
		if i < 20 {
			a["market"] = "EU"
		} else if i < 42 {
			a["service.version"] = "2"
		}
		if i < 40 {
			a["http.response.status_code"], a["error.type"] = "503", "unavailable"
		}
		rows = append(rows, request{id: fmt.Sprint(i), failed: i < 40, spans: []spanValues{{node: "api", attributes: a}}})
	}
	ds := new(comparisonCounts).differences(t.Context(), rows, 0)
	if len(ds) != 2 || ds[0].Attribute != "market" || ds[0].Value != "EU" || ds[0].Affected != 20 || ds[0].Total != 20 ||
		ds[1].Attribute != "service.version" || ds[1].Value != "2" || ds[1].Affected != 20 || ds[1].Total != 22 {
		t.Fatalf("lost the two distinct associations: %v", ds)
	}
}

func TestComparisonSeparatesRolloutsOnDifferentServices(t *testing.T) {
	var rows []request
	for i := range 100 {
		r := request{id: fmt.Sprint(i), failed: i < 40}
		// Two services with the same release number can be on different
		// versions in the same trace. The third always mirrors the first.
		for _, node := range []string{"api", "proxy", "tax"} {
			v := "1"
			if i == 0 || i == 39 || node == "tax" && i > 20 && i < 39 || node != "tax" && i > 0 && i < 19 {
				v = "2"
			}
			sp := spanValues{node: node, attributes: map[string]string{"service.version": v}}
			r.spans = append(r.spans, sp, sp) // repeated calls
		}
		rows = append(rows, r)
	}
	ds := new(comparisonCounts).differences(t.Context(), rows, 0)
	if len(ds) != 2 || ds[0].Node != "api" || ds[1].Node != "tax" {
		t.Fatalf("independent rollouts collapsed or propagated value repeated: %v", ds)
	}
	for _, d := range ds {
		if d.Value != "2" || d.Total != 20 || d.Affected != 20 || d.OthersTotal != 80 || d.OthersAffected != 20 {
			t.Fatal(d)
		}
	}
}

func TestSlowComparisonBoundaries(t *testing.T) {
	for _, tc := range []struct {
		fast, slow int64 // nanoseconds
		want       bool
	}{
		{5e6, 15e6 - 1, false},
		{5e6, 15e6, true},
		{12e6 + 1, 24e6 + 1, false},
		{12e6 + 1, 24e6 + 2, true},
	} {
		g := new(fleetgrpc.AppTraceGroup)
		c := comparison{group: g}
		// Exactly 35% versus 15% slow, at the 20 percentage point cutoff.
		for i := range 200 {
			r := request{id: fmt.Sprint(i), duration: tc.fast}
			if i < 100 {
				r.spans = []spanValues{{attributes: map[string]string{"region": "EU"}}}
			}
			if i < 35 || i >= 100 && i < 115 {
				r.duration = tc.slow
			}
			c.rows = append(c.rows, r)
		}
		if err := c.compare(t.Context(), new(comparisonCounts)); err != nil {
			t.Fatal(err)
		}
		ds := g.GetComparison().GetDifferences()
		if len(ds) > 0 != tc.want || tc.want && (ds[0].SlowAtMs != float64(tc.slow)/1e6 || ds[0].Affected != 35 ||
			ds[0].OthersAffected != 15 || ds[0].AffectedTraceId != "0" || ds[0].OtherTraceId != "115") {
			t.Errorf("%+v: %v", tc, ds)
		}
	}
}

func TestShortenedRoutePageKeepsItsOriginalOrder(t *testing.T) {
	s := New(DefaultBytes, now)
	for i, id := range []string{"first", "second", "third"} {
		sp := observed(id, "client", "root", "api", "db", 100, int64(10-i), false)
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{sp}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Slowest: true}
	var cursors TracePage
	out, err := s.QueryPage(t.Context(), q, &cursors)
	if err != nil || len(out.Traces) != 3 || out.NextCursor != "" {
		t.Fatalf("initial page: %v, %v", out, err)
	}
	// During formatting, a late root makes the last result the slowest.
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{
		observed("third", "root", "", "web", "api", 90, 100, true),
		observed("new", "root", "", "web", "api", 200, 1, false),
	}}, now)
	q.Cursor = cursors.After(1)
	next := read(t, s, q)
	if len(next.Traces) != 2 || next.Traces[0].Id != "second" || next.Traces[1].Id != "third" || !next.Traces[1].Error {
		t.Fatal(next)
	}
}

func TestComparisonsSkipUnrelatedControls(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 4000 {
		r := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 1, false)
		r.Span.Attributes = map[string]string{"http.route": fmt.Sprintf("/items/%d", i)}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), ErrorsOnly: true, Text: "/items", Limit: 1}
	allocs := testing.AllocsPerRun(3, func() {
		out := read(t, s, q)
		if out.GetMatchingTraces() != 0 || len(out.ByRoot.Groups) != 0 {
			t.Fatal("success-only operation on failure page")
		}
	})
	// There are no failing operations to compare. A map and a slice for
	// every successful route used to add two allocations per trace.
	if allocs >= 1000 {
		t.Fatalf("%.0f allocations for a page with no matching operations", allocs)
	}
}

func TestComparisonManyRoutes(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 4000 {
		r := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 1, i%4 < 2)
		r.Span.Attributes = map[string]string{"http.route": fmt.Sprintf("/items/%d", i/2)}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}
	allocs := testing.AllocsPerRun(3, func() {
		out := read(t, s, q)
		if out.GetMatchingTraces() != 4000 || out.GetMatchingFailedTraces() != 2000 || len(out.ByRoot.Groups) != 5 ||
			out.ByRoot.Groups[0].GetRoute() != "/items/0" || out.ByRoot.Groups[4].GetRoute() != "/items/1" {
			t.Fatal("lost the top failures or the slowest success")
		}
	})
	if allocs >= 1000 {
		t.Fatalf("%.0f allocations for five displayed groups", allocs)
	}
}

func TestCompareNewestMatchingRequests(t *testing.T) {
	s := New(DefaultBytes, now)
	const n = 4096
	// Out-of-order arrival, with the route filter on a child span. The
	// successful controls that don't match must not take up window slots.
	for i := range n {
		j := i * 1093 % n
		id := fmt.Sprint(j)
		failed := j%4 == 0
		root := observed(id, "root", "", "api", "", int64(j), 10, failed)
		child := observed(id, "child", "root", "db", "", int64(j), 1, failed)
		if j%2 == 0 {
			child.Span.Name = "price"
		}
		if failed {
			child.Span.Attributes = map[string]string{"region": "EU"}
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{root, child}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), RouteOnly: proto.Bool(true), Text: "price", Limit: 1}
	for _, errorsOnly := range []bool{false, true} {
		q.ErrorsOnly = errorsOnly
		g := read(t, s, q).ByRoot.Groups[0]
		ds := g.GetComparison().GetDifferences()
		if !g.GetComparison().GetLimited() || len(ds) != 1 || ds[0].Affected != 512 || ds[0].Total != 512 ||
			ds[0].OthersTotal != 512 || ds[0].OthersAffected != 0 || ds[0].AffectedTraceId != "4092" || ds[0].OtherTraceId != "4094" {
			t.Fatalf("errors_only=%v: %v", errorsOnly, g)
		}
	}
}

func TestComparisonRouteMatchingDoesNotCopyLongFields(t *testing.T) {
	s := New(DefaultBytes, now)
	r := observed("request", "root", "", "api", "", 1, 10, false)
	r.Span.Name = strings.Repeat("A", 1024)
	r.Span.Attributes = map[string]string{"http.route": strings.Repeat("B", 1000) + "/CHECKOUT"}
	s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
	tr := s.traces["request"].trace
	q := query{req: &fleetgrpc.QueryApplicationTelemetryRequest{RouteOnly: proto.Bool(true)}, text: "checkout"}
	// The filter runs for the page and for each successful control, while
	// the store is locked. Don't allocate lowercase copies per trace.
	if n := testing.AllocsPerRun(100, func() {
		if !q.matchText(tr) {
			t.Fatal("missed uppercase HTTP route")
		}
	}); n != 0 {
		t.Fatalf("%.0f allocations per control", n)
	}
}

func TestComparisonRouteBucketsUseExactKeys(t *testing.T) {
	s := New(DefaultBytes, now)
	var rows []groupRow
	for i, route := range []string{"/pay", "/cart", "/pay", "/cart", "/returns"} {
		r := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 1, route == "/cart")
		r.Span.Attributes = map[string]string{"http.route": route}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{r}}, now)
		// Force all three routes into the same bucket.
		rows = append(rows, groupRow{hash: 1, e: s.traces[r.TraceID]})
	}
	top, err := topGroups(t.Context(), rows)
	if err != nil || len(top) != 3 || top[0].root.route != "/cart" || top[0].failed != 2 ||
		top[1].root.route != "/pay" || top[1].total != 2 || top[2].root.route != "/returns" || top[2].total != 1 {
		t.Fatalf("grouping after collision: %v %v", top, err)
	}
}

func TestRouteSearchLowercase(t *testing.T) {
	for _, text := range []string{"GET /ABC", "GET /SãoPaulo", "/ОПЛАТА/東京", "/Kİ", strings.Repeat("Ⱥ", 512) + "…"} {
		for _, lower := range []string{"abc", "/são", "оплата", "/ki", "ⱥ…", "other"} {
			if containsLower(text, lower) != strings.Contains(strings.ToLower(text), lower) {
				t.Errorf("changed case-insensitive match for %q in %q", lower, text)
			}
		}
	}
}

func TestComparisonsReuseCountersAcrossRoutes(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 900 {
		route := fmt.Sprintf("/route/%d", i%3)
		sp := observed(fmt.Sprint(i), "s", "", "api", "", int64(i), 10, i%4 == 0)
		sp.Span.Attributes = map[string]string{"http.route": route}
		for j := range 40 {
			// Repeated on three requests per operation, not unique labels.
			sp.Span.Attributes[fmt.Sprint("label", j)] = fmt.Sprint(i / 9)
		}
		switch i % 4 {
		case 0:
			sp.Span.Attributes["market"] = "EU"
		case 1:
			sp.Span.Attributes["cache.hit"] = "false"
			sp.End += 50e6
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{sp}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}
	n := testing.AllocsPerRun(3, func() {
		out := read(t, s, q)
		if len(out.ByRoot.Groups) != 3 {
			t.Fatal("wrong operation count")
		}
		for _, g := range out.ByRoot.Groups {
			ds := g.GetComparison().GetDifferences()
			if len(ds) != 2 || ds[0].Attribute != "market" || ds[1].Attribute != "cache.hit" ||
				ds[0].Affected != 75 || ds[0].OthersTotal != 225 || ds[1].Affected != 75 || ds[1].OthersTotal != 150 {
				t.Fatal(g)
			}
		}
	})
	// Counters should not need an allocation for each of the 12,000
	// labels that pass the repeated-value screen.
	if n >= 6000 {
		t.Fatalf("%.0f allocations across three comparisons", n)
	}
}

func TestComparisonSkipsCutOperations(t *testing.T) {
	for _, field := range []string{"name", "route", "oversize route"} {
		s := New(DefaultBytes, now)
		for i := 1; i <= 20; i++ {
			// Two operations with no failures in common. They can have
			// identical display text once a long shared prefix is cut.
			market, code := "US", 1
			if i <= 5 {
				market, code = "EU", 2
			}
			name, route := "POST", "/"
			switch field {
			case "name":
				name = strings.Repeat("a", 1024) + market
			case "route":
				route += strings.Repeat("a", 1024) + market
			case "oversize route":
				route += strings.Repeat(market, 2400)
			}
			body := fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[{
				"traceId":"%032x","spanId":"%016x","name":%q,"startTimeUnixNano":"100","endTimeUnixNano":"200",
				"status":{"code":%d},"attributes":[{"key":"http.route","value":{"stringValue":%q}},{"key":"market","value":{"stringValue":%q}}]
			}]}]}]}`, i, i, name, code, route, market)
			s.Add(appview.DecodeOTLP(&tap.Record{Node: "api", Body: []byte(body)}, nil, now), now)
		}
		got := read(t, s, &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1})
		if got.GetMatchingTraces() != 20 || got.GetMatchingFailedTraces() != 5 {
			t.Fatalf("%s: lost requests", field)
		}
		for _, g := range got.ByRoot.Groups {
			if g.Comparison != nil {
				t.Errorf("%s: cross-operation difference after clipping: %v", field, g.Comparison)
			}
		}
	}
}

func TestComparisonWindowAllocations(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 2 * maxRequests {
		id := fmt.Sprint(i)
		root := observed(id, "root", "", "api", "", int64(i), 10, false)
		child := observed(id, "child", "root", "tax", "", int64(i+1), 5, i%4 == 0)
		if child.Span.Error != "" {
			child.Span.Attributes = map[string]string{"market": "EU"}
		}
		s.Add(appview.Batch{Spans: []appview.ObservedSpan{root, child}}, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}
	n := testing.AllocsPerRun(3, func() {
		c := read(t, s, q).ByRoot.Groups[0].Comparison
		if !c.GetLimited() || len(c.Differences) != 1 || c.Differences[0].Affected != maxRequests/4 ||
			c.Differences[0].OtherTraceId != fmt.Sprint(2*maxRequests-1) {
			t.Fatal(c)
		}
	})
	// Copy endpoints into one buffer for the window. One allocation per
	// trace would cost over 5,000 allocations under the lock on a full page.
	if n >= maxRequests/2 {
		t.Fatalf("%.0f allocations for one comparison window", n)
	}
}

func TestComparisonAdjustedProbabilityBoundary(t *testing.T) {
	// Three failures in four of sixteen requests has upper tail
	// C(13,1)/C(16,4) = 1/140. Seven values put it exactly at 5%.
	for _, tested := range []int{7, 8} {
		var rows []request
		for i := range 16 {
			attrs := map[string]string{}
			if i < 4 {
				attrs["region"] = "south"
			}
			for j := 1; j < tested; j++ {
				if i >= 3+j && i < 6+j {
					attrs[fmt.Sprint("extra", j)] = "yes"
				}
			}
			rows = append(rows, request{id: fmt.Sprint(i), failed: i < 3, spans: []spanValues{{node: "api", attributes: attrs}}})
		}
		ds := new(comparisonCounts).differences(t.Context(), rows, 0)
		if tested == 7 && (len(ds) != 1 || ds[0].Attribute != "region") || tested == 8 && len(ds) != 0 {
			t.Errorf("%d tested values: %v", tested, ds)
		}
	}
}

func TestComparisonRepeatedFailures(t *testing.T) {
	s := New(DefaultBytes, now)
	for i := range 512 {
		var batch appview.Batch
		for j := range 12 {
			span := observed(fmt.Sprint(i), fmt.Sprint(j), "", "api", "", int64(i), 10, true)
			span.Span.Error = fmt.Sprintf("attempt %d", j)
			batch.Spans = append(batch.Spans, span)
		}
		s.Add(batch, now)
	}
	q := &fleetgrpc.QueryApplicationTelemetryRequest{GroupByRoot: proto.Bool(true), Limit: 1}
	n := testing.AllocsPerRun(3, func() {
		g := read(t, s, q).ByRoot.Groups[0]
		if g.Failed != 512 || !g.GetSameErrors() || g.Comparison != nil {
			t.Fatal("all requests failed with the same set of errors")
		}
	})
	if n >= 512 {
		t.Fatalf("%.0f allocations for a single repeated error set", n)
	}
}
