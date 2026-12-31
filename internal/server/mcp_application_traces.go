package server

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/server/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
)

type FleetAppTracesInput struct {
	mcpAppSearch
	Service    string `json:"service,omitempty" jsonschema:"node ID or unique service name, including callers and peers"`
	Route      string `json:"route,omitempty" jsonschema:"case-insensitive substring of an HTTP route or span name"`
	ErrorsOnly bool   `json:"errors_only,omitempty" jsonschema:"only requests with a failed span"`
	Slowest    bool   `json:"slowest,omitempty" jsonschema:"longest requests first instead of newest first"`
}

type FleetAppTracesOutput struct {
	mcpAppInfo
	TotalTraces        *uint32             `json:"total_traces,omitempty" jsonschema:"all requests in the time and service scope"`
	FailedTraces       *uint32             `json:"failed_traces,omitempty" jsonschema:"failed requests in that scope"`
	MatchingTraces     *uint32             `json:"matching_traces,omitempty" jsonschema:"requests matching all filters before paging"`
	MatchingFailed     *uint32             `json:"matching_failed_traces,omitempty" jsonschema:"failed requests matching all filters before paging"`
	Comparisons        []mcpAppComparison  `json:"comparisons,omitempty" jsonschema:"up to five root operations on the first page of a route search"`
	ComparisonsOmitted bool                `json:"comparisons_omitted,omitempty" jsonschema:"more differences than fit on this page"`
	Traces             []mcpAppTraceSample `json:"traces"`
	NextCursor         string              `json:"next_cursor,omitempty"`
}

type mcpAppTraceSample struct {
	TraceID     string            `json:"trace_id"`
	Time        string            `json:"time"`
	Name        string            `json:"name"`
	DurationMS  float64           `json:"duration_ms"`
	Error       bool              `json:"error"`
	HTTPStatus  string            `json:"http_status,omitempty"`
	Path        []string          `json:"service_path,omitempty" jsonschema:"observed node IDs leading to the failure or longest leaf"`
	PathCut     int               `json:"path_cut,omitempty" jsonschema:"earlier nodes omitted from the path"`
	Failure     *mcpAppSpanSample `json:"failure,omitempty"`
	LongestLeaf *mcpAppSpanSample `json:"longest_leaf,omitempty"`
	MoreSpans   bool              `json:"more_spans,omitempty" jsonschema:"preview omits later spans available through fleet_app_trace"`
}

type mcpAppSpanSample struct {
	SpanID         string      `json:"span_id"`
	Node           string      `json:"node"`
	Peer           string      `json:"peer,omitempty"`
	Name           string      `json:"name"`
	DurationMS     float64     `json:"duration_ms"`
	Error          string      `json:"error,omitempty"`
	DBSystem       string      `json:"db_system,omitempty"`
	DBOperation    string      `json:"db_operation,omitempty"`
	PeerErrors     []mcpAppLog `json:"nearby_peer_errors,omitempty" jsonschema:"untraced peer error logs within one second of span end; time proximity only"`
	MorePeerErrors bool        `json:"more_peer_errors,omitempty" jsonschema:"peer error preview truncated; search fleet_app_logs for the peer"`
}

func appSpanSample(sp *fleetgrpc.AppSpan) *mcpAppSpanSample {
	return &mcpAppSpanSample{SpanID: sp.Id, Node: appNodeID(sp.Node), Peer: appNodeID(sp.Peer),
		Name: appShort(sp.Name, 160), DurationMS: sp.Duration, Error: appShort(sp.Error, 240),
		DBSystem:    appShort(cmp.Or(sp.Attributes["db.system.name"], sp.Attributes["db.system"]), 64),
		DBOperation: appShort(cmp.Or(sp.Attributes["db.operation.name"], sp.Attributes["db.operation"]), 64)}
}

// Follow actual parent IDs, not timestamps. Clocks on the two sides of
// an RPC can disagree. Stop on a cycle or a missing parent.
func (out *mcpAppTraceSample) path(sp *fleetgrpc.AppSpan, byID map[string]*fleetgrpc.AppSpan) {
	if sp == nil {
		return
	}
	var last string
	left := 1800
	add := func(node string) {
		if node == "" || node == last {
			return
		}
		last = node
		id := appNodeID(node)
		left -= appSize(id) + 1
		if left < 0 || len(out.Path) == 10 {
			out.PathCut++
		} else {
			out.Path = append(out.Path, id)
		}
	}
	add(sp.Peer)
	for sp != nil {
		add(sp.Node)
		out.HTTPStatus = appShort(cmp.Or(sp.Attributes["http.response.status_code"], sp.Attributes["http.status_code"], out.HTTPStatus), 8)
		delete(byID, sp.Id)
		parent := byID[sp.Parent]
		if parent == nil {
			add(sp.GetCaller())
		}
		sp = parent
	}
	slices.Reverse(out.Path)
}

// Match the panel's failure origin: the earliest failed span with no
// failed descendant. A successful child does not disqualify its parent.
// Walk each ancestor at most once, including in a broken parent cycle.
func appTraceSample(t *fleetgrpc.AppTrace) mcpAppTraceSample {
	out := mcpAppTraceSample{TraceID: t.Id, Time: appTimestamp(t.Time), Name: appShort(t.Name, 160),
		DurationMS: t.Duration, Error: t.Error, MoreSpans: t.MoreSpans}
	parents := make(map[string]bool)
	byID := make(map[string]*fleetgrpc.AppSpan, len(t.Spans))
	for _, span := range t.Spans {
		byID[span.Id] = span
		if span.Parent != "" {
			parents[span.Parent] = true
		}
	}
	propagated := make(map[string]bool)
	var first, failure, leaf *fleetgrpc.AppSpan
	for _, span := range t.Spans {
		if !parents[span.Id] && (leaf == nil || span.Duration > leaf.Duration) {
			leaf = span
		}
		if span.Error == "" {
			continue
		}
		if first == nil || span.Start < first.Start {
			first = span
		}
		for p := byID[span.Parent]; p != nil && !propagated[p.Id]; p = byID[p.Parent] {
			propagated[p.Id] = true
		}
	}
	for _, span := range t.Spans {
		if span.Error != "" && !propagated[span.Id] && (failure == nil || span.Start < failure.Start) {
			failure = span
		}
	}
	failure = cmp.Or(failure, first) // all failures in a cycle
	if failure != nil {
		out.Failure = appSpanSample(failure)
	}
	if leaf != nil && leaf != failure && len(t.Spans) > 1 {
		out.LongestLeaf = appSpanSample(leaf)
	}
	out.path(cmp.Or(failure, leaf), byID)
	return out
}

func (s *service) mcpAppTraces(ctx context.Context, _ *mcp.CallToolRequest, in FleetAppTracesInput) (*mcp.CallToolResult, FleetAppTracesOutput, error) {
	var out FleetAppTracesOutput
	req, anchor, err := in.request("traces")
	if err != nil {
		return nil, out, err
	}
	var note string
	if in.Service != "" {
		req.Nodes, note, err = s.appNodes(in.FleetInstanceInput, []string{in.Service})
		if err != nil {
			return nil, out, err
		}
	}
	req.Text, req.RouteOnly, req.ErrorsOnly, req.Slowest = in.Route, proto.Bool(true), in.ErrorsOnly, in.Slowest
	if strings.TrimSpace(in.Route) != "" {
		req.GroupByRoot = proto.Bool(true)
	}
	var cursors telemetry.TracePage
	reply, err := s.queryApplicationTelemetry(ctx, req, &cursors)
	if err != nil {
		return nil, out, mcpAppErr(err)
	}
	out = FleetAppTracesOutput{mcpAppInfo: appInfo(reply.Sources)}
	out.Telemetry.note(note)
	if reply.GetTotalTraces() != 0 {
		out.TotalTraces, out.FailedTraces = reply.TotalTraces, reply.FailedTraces
		out.MatchingTraces, out.MatchingFailed = reply.MatchingTraces, reply.MatchingFailedTraces
	} else if out.Telemetry.HasTraces {
		out.Telemetry.note("No traces retained for this service and time range.")
	}
	for _, g := range reply.GetByRoot().GetGroups() {
		if g.Comparison != nil {
			out.Comparisons = append(out.Comparisons, appComparison(g))
		}
	}
	if len(out.Comparisons) > 0 {
		out.Notice += appComparisonNotice
		if in.ErrorsOnly {
			out.Notice += " Comparisons include successes even with errors_only."
		}
	}
	out.Traces = make([]mcpAppTraceSample, 0, len(reply.Traces))
	for _, tr := range reply.Traces {
		out.Traces = append(out.Traces, appTraceSample(tr))
	}
	out.NextCursor = appCursor(anchor, reply.NextCursor)
	// Preview sizes depend on repeated node IDs, the service path and
	// comparison evidence. Fit a prefix without querying a moving store
	// again or rescoring the same operation on every attempt.
	if traces := out.Traces; len(traces) > 1 && appSize(out) > appPageBytes {
		keep := func(n int) {
			out.Traces = traces[:n]
			out.NextCursor = appCursor(anchor, cursors.After(n))
		}
		n := sort.Search(len(traces)-1, func(i int) bool {
			keep(i + 1)
			return appSize(out) > appPageBytes
		})
		keep(max(1, n))
	}
	for len(out.Comparisons) > 0 && appSize(out) > appPageBytes {
		out.ComparisonsOmitted = true
		last := &out.Comparisons[len(out.Comparisons)-1]
		if n := len(last.Differences); n > 1 {
			last.Differences = last.Differences[:n-1]
		} else {
			out.Comparisons = out.Comparisons[:len(out.Comparisons)-1]
		}
	}
	return nil, out, nil
}

type FleetAppTraceInput struct {
	FleetInstanceInput
	TraceID string `json:"trace_id" jsonschema:"nonzero 32-digit hexadecimal ID from fleet_app_traces or fleet_app_logs"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum spans, 1 to 100 (default 40)"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"next_cursor from this trace's previous page"`
}

type FleetAppTraceOutput struct {
	mcpAppInfo
	TraceID    string       `json:"trace_id"`
	Name       string       `json:"name,omitempty"`
	Time       string       `json:"time,omitempty"`
	DurationMS float64      `json:"duration_ms"`
	Error      bool         `json:"error"`
	Spans      []mcpAppSpan `json:"spans"`
	TraceLogs  []mcpAppLog  `json:"trace_logs,omitempty" jsonschema:"latest three logs with this trace ID; fleet_app_logs has the rest"`
	PeerErrors []mcpAppLog  `json:"nearby_peer_errors,omitempty" jsonschema:"untraced peer error logs within one second of a failed span's end; time proximity only"`
	MoreLogs   bool         `json:"more_logs,omitempty" jsonschema:"additional logs available via fleet_app_logs"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type mcpAppSpan struct {
	SpanID            string            `json:"span_id"`
	Parent            string            `json:"parent,omitempty" jsonschema:"parent span_id"`
	Node              string            `json:"node"`
	Caller            string            `json:"caller,omitempty"`
	Peer              string            `json:"peer,omitempty"`
	Name              string            `json:"name"`
	Kind              string            `json:"kind"`
	StartMS           float64           `json:"start_ms" jsonschema:"offset from trace start"`
	DurationMS        float64           `json:"duration_ms"`
	Error             string            `json:"error,omitempty"`
	Attributes        map[string]string `json:"attributes,omitempty"`
	OmittedAttributes int               `json:"omitted_attributes,omitempty" jsonschema:"attributes that could not fit in this span"`
}

func (out *FleetAppTraceOutput) fit() {
	// Logs are searchable independently. Keep all the paged spans.
	for appSize(out) > appPageBytes {
		if n := len(out.PeerErrors); n > 0 {
			out.MoreLogs = true
			out.PeerErrors = out.PeerErrors[:n-1]
		} else if n := len(out.TraceLogs); n > 0 {
			out.MoreLogs = true
			out.TraceLogs = out.TraceLogs[:n-1]
		} else {
			// Only an individual span can exceed the store's page budget.
			sp := &out.Spans[0]
			attrs := sp.Attributes
			sp.Attributes = make(map[string]string)
			sp.OmittedAttributes = len(attrs)
			left := appPageBytes - appSize(out) - len(`,"attributes":{}`)
			keys := slices.Sorted(maps.Keys(attrs))
			for _, needed := range []bool{true, false} {
				for _, k := range keys {
					if appview.IsMeasurementKey(k) != needed {
						continue
					}
					cost := appSize(k) + appSize(attrs[k]) + 2
					if cost <= left {
						sp.Attributes[k] = attrs[k]
						sp.OmittedAttributes--
						left -= cost
					}
				}
			}
			return
		}
	}
}

func (s *service) mcpAppTrace(ctx context.Context, _ *mcp.CallToolRequest, in FleetAppTraceInput) (*mcp.CallToolResult, FleetAppTraceOutput, error) {
	var out FleetAppTraceOutput
	if err := in.validateApp(); err != nil {
		return nil, out, err
	}
	if in.TraceID == "" {
		return nil, out, errors.New("trace_id is required")
	}
	limit, err := appLimit(in.Limit, 40, 100)
	if err != nil {
		return nil, out, err
	}
	req := &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: in.Fleet, Instance: in.Instance, TraceId: in.TraceID, Limit: limit, Cursor: in.Cursor, PageBytes: proto.Uint32(appRowBytes)}
	reply, err := s.QueryApplicationTelemetry(ctx, req)
	if err != nil {
		return nil, out, mcpAppErr(err)
	}
	out.mcpAppInfo = appInfo(reply.Sources)
	if len(reply.Traces) == 0 {
		if out.Telemetry.Detail != "" && !out.Telemetry.HasTraces {
			return nil, out, errors.New(appDataNotice + " " + out.Telemetry.Detail)
		}
		return nil, out, errors.New("trace not found in retained history")
	}
	tr := reply.Traces[0]
	out.TraceID, out.Name, out.Time, out.DurationMS, out.Error = tr.Id, appShort(tr.Name, 1024), appTimestamp(tr.Time), tr.Duration, tr.Error
	out.Spans = make([]mcpAppSpan, 0, len(tr.Spans))
	for _, sp := range tr.Spans {
		out.Spans = append(out.Spans, mcpAppSpan{SpanID: sp.Id, Parent: sp.Parent, Node: appNodeID(sp.Node),
			Caller: appNodeID(sp.GetCaller()), Peer: appNodeID(sp.Peer), Name: appShort(sp.Name, 1024), Kind: sp.Kind,
			StartMS: sp.Start, DurationMS: sp.Duration, Error: appShort(sp.Error, 1024), Attributes: sp.Attributes})
	}
	out.NextCursor = reply.NextCursor
	if in.Cursor == "" {
		logs, err := s.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
			Fleet: in.Fleet, Instance: in.Instance, Kind: "logs", TraceId: tr.Id, Limit: 3, PageBytes: proto.Uint32(2048),
		})
		if err != nil {
			return nil, out, mcpAppErr(err)
		}
		for _, l := range logs.Lines {
			out.TraceLogs = append(out.TraceLogs, appLog(l, 320, ""))
		}
		out.MoreLogs = logs.NextCursor != ""
		if tr.Error {
			sample := appTraceSample(tr)
			var more bool
			out.PeerErrors, more, err = s.peerErrors(ctx, in.FleetInstanceInput, tr, sample.Failure)
			if err != nil {
				return nil, out, mcpAppErr(err)
			}
			out.MoreLogs = out.MoreLogs || more
		}
	}
	out.fit()
	return nil, out, nil
}

// A database or other uninstrumented peer may have only stderr. Keep
// these lines separate from logs correlated by trace ID, and never
// attribute a line with another request's ID to this one.
func (s *service) peerErrors(ctx context.Context, in FleetInstanceInput, tr *fleetgrpc.AppTrace, failure *mcpAppSpanSample) ([]mcpAppLog, bool, error) {
	if failure == nil || failure.Peer == "" {
		return nil, false, nil
	}
	for _, sp := range tr.Spans {
		if sp.Id != failure.SpanID {
			continue
		}
		end := tr.Time + int64(sp.Start+sp.Duration)
		return s.appErrorPreview(ctx, in, max(0, end-1000), end+1001, sp.Peer)
	}
	return nil, false, nil
}
