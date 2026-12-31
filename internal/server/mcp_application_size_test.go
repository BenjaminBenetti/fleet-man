package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Count the actual JSON a client reads. A single span can exceed the
// store's page hint. JSON escaping can multiply the size of its attributes.
func TestMCPApplicationPageSizes(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		cs := mcpConnect(t, a.service)
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		text := strings.Repeat("<&>", 320)
		nodes := make([]string, 25)
		for i := range nodes {
			name := fmt.Sprintf("worker-%02d-%s", i, strings.Repeat("x", 190))
			nodes[i] = "compose/shop/" + name
			snapshot.Frame.Nodes = append(snapshot.Frame.Nodes, &fleetgrpc.AppNode{
				Id: nodes[i], Name: name, Status: "failing", Reason: text[:300], Actions: []string{"logs"},
			})
		}
		p.send(t, snapshot)
		<-frames
		now := time.Now()
		for i, node := range nodes {
			id := fmt.Sprintf("%032x", i+1)
			shopSpan(t, p, node, id, "0000000000000001", "", text, text, now, 100)
			shopSpan(t, p, nodes[(i+1)%len(nodes)], id, "0000000000000002", "0000000000000001", text, text, now, 90)
			p.send(t, appview.Event{Logs: &fleetgrpc.ApplicationLogsReply{Lines: []*fleetgrpc.AppLogLine{
				{Node: node, Time: now.UnixMilli(), Level: "error", Text: strings.Repeat(text, 6)},
			}}})
		}
		var attrs []string
		for i := range 16 {
			attrs = append(attrs, fmt.Sprintf(`{"key":"attr.%d","value":{"stringValue":%q}}`, i, text))
		}
		body := fmt.Sprintf(`{"resourceSpans":[{"scopeSpans":[{"spans":[{
			"traceId":%q,"spanId":"0000000000000001","kind":2,"name":"heavy",
			"startTimeUnixNano":"%d","endTimeUnixNano":"%d","attributes":[%s]
		}]}]}]}`, appBadID, now.UnixNano(), now.UnixNano(), strings.Join(attrs, ","))
		p.send(t, appview.Event{Export: &tap.Record{Node: nodes[0], Body: []byte(body)}})
		time.Sleep(time.Second)
		synctest.Wait()

		for _, tc := range []struct {
			tool          string
			args          map[string]any
			key, identity string
			total         int
		}{
			{"map", map[string]any{"limit": 50}, "nodes", "id", 26},
			{"summary", map[string]any{}, "requests", "", 0},
			{"traces", map[string]any{"limit": 25}, "traces", "trace_id", 26},
			{"trace", map[string]any{"trace_id": appBadID}, "spans", "span_id", 1},
			{"logs", map[string]any{"limit": 25}, "lines", "node", 25},
		} {
			tc.args["fleet"], tc.args["instance"] = "alpha", "i1"
			seen := make(map[string]bool)
			for {
				res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "fleet_app_" + tc.tool, Arguments: tc.args})
				if err != nil || res.IsError {
					t.Fatalf("%s: %v %v", tc.tool, res, err)
				}
				raw := toolText(res)
				var page map[string]any
				if err := json.Unmarshal([]byte(raw), &page); err != nil {
					t.Fatal(err)
				}
				if len(raw) > 8<<10 {
					t.Errorf("%s returned %d bytes", tc.tool, len(raw))
				}
				rows, ok := page[tc.key].([]any)
				if !ok || len(rows) == 0 {
					t.Fatalf("lost all %s", tc.key)
				}
				if tc.tool == "summary" {
					if page["omitted"] == nil || page["total_traces"] != float64(26) {
						t.Error("missing summary omissions or counts")
					}
					break
				}
				for _, r := range rows {
					row := r.(map[string]any)
					id := row[tc.identity].(string)
					if seen[id] {
						t.Fatalf("duplicate %s row", tc.tool)
					}
					seen[id] = true
					switch tc.tool {
					case "trace":
						if int(row["omitted_attributes"].(float64))+len(row["attributes"].(map[string]any)) != len(attrs) || page["more_logs"] != nil {
							t.Error("wrong omissions on oversized span")
						}
					case "logs":
						if int(row["cut"].(float64))+len(row["text"].(string)) != 6*len(text) {
							t.Error("wrong log cut")
						}
					}
				}
				if page["next_cursor"] == nil {
					break
				}
				tc.args["cursor"] = page["next_cursor"]
			}
			if len(seen) != tc.total {
				t.Errorf("%s: got %d of %d", tc.tool, len(seen), tc.total)
			}
		}
	})
}

func TestOversizedSpanKeepsRequestEvidence(t *testing.T) {
	// The store retains route, status and peer fields even if an exporter
	// sends many large custom tags. The agent needs them for the same span.
	attrs := map[string]string{
		"http.route":                "/orders/" + strings.Repeat("group/", 40),
		"http.response.status_code": "503",
		"server.address":            "database",
		"error.type":                "timeout",
	}
	for i := range 44 {
		attrs[fmt.Sprintf("extra.%02d", i)] = strings.Repeat("x", 200)
	}
	out := FleetAppTraceOutput{Spans: []mcpAppSpan{{Node: "api", Name: "GET", Error: "timeout", Attributes: attrs}}}
	out.fit()
	got := out.Spans[0]
	for _, key := range []string{"http.route", "http.response.status_code", "server.address", "error.type"} {
		if got.Attributes[key] != attrs[key] {
			t.Errorf("lost %s to lower-priority tags", key)
		}
	}
	if appSize(out) > appPageBytes || got.OmittedAttributes+len(got.Attributes) != len(attrs) {
		t.Error("invalid page or omission count")
	}
}

func TestMCPApplicationComparisonSizes(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		cs := mcpConnect(t, a.service)
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		snapshot.Frame.Nodes[0].Id = strings.Repeat("<", 120)
		p.send(t, snapshot)
		<-frames
		start := time.Now().Add(-time.Minute)
		for group := range 5 {
			var spans []string
			for i := range 20 {
				id := 1 + 20*group + i
				code, attrs := 1, ""
				if i%4 == 0 {
					code = 2
					attrs = fmt.Sprintf(`{"key":%q,"value":{"stringValue":%q}},{"key":%q,"value":{"stringValue":%q}}`,
						strings.Repeat(">", 64), strings.Repeat("<", 128), strings.Repeat("&", 64), strings.Repeat(">", 128))
				}
				spans = append(spans, fmt.Sprintf(`{"traceId":"%032x","spanId":"%016x","name":"POST /checkout/%d",
				"startTimeUnixNano":"%d","endTimeUnixNano":"%d","status":{"code":%d},"attributes":[%s]}`,
					id, id, group, start.UnixNano(), start.UnixNano()+1e6, code, attrs))
			}
			body := `{"resourceSpans":[{"scopeSpans":[{"spans":[` + strings.Join(spans, ",") + `]}]}]}`
			p.send(t, appview.Event{Export: &tap.Record{Node: snapshot.Frame.Nodes[0].Id, Body: []byte(body)}})
		}
		synctest.Wait()
		var summary FleetAppSummaryOutput
		appTool(t, cs, "summary", nil, &summary)
		if len(summary.Omitted) == 0 || len(summary.Requests) == 0 || len(summary.Requests[0].Differences) == 0 {
			t.Fatalf("lost evidence or omission notice in %d-byte summary", appSize(summary))
		}
		var out FleetAppTracesOutput
		appTool(t, cs, "traces", map[string]any{"route": "checkout"}, &out)
		if !out.ComparisonsOmitted || len(out.Comparisons) == 0 || len(out.Comparisons[0].Differences) == 0 || out.NextCursor == "" || len(out.Traces) == 0 {
			t.Fatalf("lost evidence, omission notice or cursor in %d-byte trace list", appSize(out))
		}
	})
}

func TestRoutePageFitsOneSnapshot(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		cs := mcpConnect(t, a.service)
		frames, leave := a.watch(t)
		defer leave()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		snapshot.Frame.Nodes = append(snapshot.Frame.Nodes, &fleetgrpc.AppNode{Id: "tax", Group: "g", Status: "running"})
		p.send(t, snapshot)
		<-frames
		now := time.Now().Add(-time.Minute)
		for i := range 30 {
			failure := ""
			if i%4 == 0 {
				failure = "failed"
				shopSpan(t, p, "tax", fmt.Sprintf("%032x", i+1), "0000000000000002", "0000000000000001", "tax", failure, now, 10)
			}
			shopSpan(t, p, "n", fmt.Sprintf("%032x", i+1), "0000000000000001", "", "POST /checkout "+strings.Repeat("a", 130), failure, now, 12)
		}
		args := map[string]any{"route": "checkout", "limit": 25}
		var first FleetAppTracesOutput
		appTool(t, cs, "traces", args, &first)
		if first.NextCursor == "" || len(first.Traces) == 0 || len(first.Comparisons) != 1 {
			t.Fatal("expected more than one page and a comparison")
		}
		args["cursor"] = first.NextCursor
		var next FleetAppTracesOutput
		appTool(t, cs, "traces", args, &next)
		if len(next.Traces) == 0 || next.Traces[0].TraceID != fmt.Sprintf("%032x", 30-len(first.Traces)) {
			t.Fatal("cursor does not follow the last visible trace")
		}
		// Fit a prefix of the original result. Repeatedly halving the
		// query limit rescans the store and leaves space unused.
		n := len(first.Traces)
		first.Traces = append(first.Traces, next.Traces[0])
		if n < 25 && appSize(first) <= appPageBytes {
			t.Fatalf("shrank the query to %d rows when %d fit in %d bytes", n, n+1, appSize(first))
		}
	})
}
