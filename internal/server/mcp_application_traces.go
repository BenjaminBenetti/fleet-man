package server

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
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
	TotalTraces    *uint32             `json:"total_traces,omitempty" jsonschema:"all requests in the time and service scope"`
	FailedTraces   *uint32             `json:"failed_traces,omitempty" jsonschema:"failed requests in that scope"`
	MatchingTraces *uint32             `json:"matching_traces,omitempty" jsonschema:"requests matching all filters before paging"`
	MatchingFailed *uint32             `json:"matching_failed_traces,omitempty" jsonschema:"failed requests matching all filters before paging"`
	Traces         []mcpAppTraceSample `json:"traces"`
	NextCursor     string              `json:"next_cursor,omitempty"`
}

type mcpAppTraceSample struct {
	TraceID     string            `json:"trace_id"`
	Time        string            `json:"time"`
	Name        string            `json:"name"`
	DurationMS  float64           `json:"duration_ms"`
	Error       bool              `json:"error"`
	HTTPStatus  string            `json:"http_status,omitempty"`
	Path        []string          `json:"service_path,omitempty" jsonschema:"observed node IDs leading to the failure or longest leaf"`
	Failure     *mcpAppSpanSample `json:"failure,omitempty"`
	LongestLeaf *mcpAppSpanSample `json:"longest_leaf,omitempty"`
	MoreSpans   bool              `json:"more_spans,omitempty" jsonschema:"only part of the trace was sampled; fleet_app_trace reads all pages"`
}

type mcpAppSpanSample struct {
	SpanID      string      `json:"span_id"`
	Node        string      `json:"node"`
	Peer        string      `json:"peer,omitempty"`
	Name        string      `json:"name"`
	DurationMS  float64     `json:"duration_ms"`
	Error       string      `json:"error,omitempty"`
	DBSystem    string      `json:"db_system,omitempty"`
	DBOperation string      `json:"db_operation,omitempty"`
	PeerErrors  []mcpAppLog `json:"nearby_peer_errors,omitempty" jsonschema:"untraced peer error logs within one second of span end; time proximity only"`
}

func appShort(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

func appSpanSample(sp *fleetgrpc.AppSpan) *mcpAppSpanSample {
	return &mcpAppSpanSample{SpanID: sp.Id, Node: appview.MaskedText(sp.Node), Peer: appview.MaskedText(sp.Peer),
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
	add := func(node string) {
		if n := len(out.Path); node != "" && (n == 0 || out.Path[n-1] != node) && n < 10 {
			out.Path = append(out.Path, appview.MaskedText(node))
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
	req.Text, req.ErrorsOnly, req.Slowest = in.Route, in.ErrorsOnly, in.Slowest
	reply, err := s.QueryApplicationTelemetry(ctx, req)
	if err != nil {
		return nil, out, mcpErr(err)
	}
	out.mcpAppInfo = appInfo(reply.Sources)
	out.Telemetry.note(note)
	if reply.GetTotalTraces() != 0 {
		out.TotalTraces, out.FailedTraces = reply.TotalTraces, reply.FailedTraces
		out.MatchingTraces, out.MatchingFailed = reply.MatchingTraces, reply.MatchingFailedTraces
	} else if out.Telemetry.HasTraces {
		out.Telemetry.note("No traces retained for this service and time range.")
	}
	out.Traces = make([]mcpAppTraceSample, 0, len(reply.Traces))
	for _, tr := range reply.Traces {
		out.Traces = append(out.Traces, appTraceSample(tr))
	}
	out.NextCursor = appCursor(anchor, reply.NextCursor)
	return nil, out, nil
}

type FleetAppTraceInput struct {
	FleetInstanceInput
	TraceID string `json:"trace_id" jsonschema:"32-digit trace ID from fleet_app_traces or fleet_app_logs"`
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
	NextCursor string       `json:"next_cursor,omitempty"`
}

type mcpAppSpan struct {
	SpanID     string            `json:"span_id"`
	Parent     string            `json:"parent,omitempty" jsonschema:"parent span_id"`
	Node       string            `json:"node"`
	Caller     string            `json:"caller,omitempty"`
	Peer       string            `json:"peer,omitempty"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	StartMS    float64           `json:"start_ms" jsonschema:"offset from trace start"`
	DurationMS float64           `json:"duration_ms"`
	Error      string            `json:"error,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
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
	req := &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: in.Fleet, Instance: in.Instance, TraceId: in.TraceID, Limit: limit, Cursor: in.Cursor, PageBytes: proto.Uint32(appPageBytes)}
	reply, err := s.QueryApplicationTelemetry(ctx, req)
	if err != nil {
		return nil, out, mcpErr(err)
	}
	out.mcpAppInfo = appInfo(reply.Sources)
	if len(reply.Traces) == 0 {
		if out.Telemetry.Detail != "" && !out.Telemetry.HasTraces {
			return nil, out, errors.New(appDataNotice + " " + out.Telemetry.Detail)
		}
		return nil, out, errors.New("trace not found in retained history")
	}
	tr := reply.Traces[0]
	out.TraceID, out.Name, out.Time, out.DurationMS, out.Error = tr.Id, tr.Name, appTimestamp(tr.Time), tr.Duration, tr.Error
	out.Spans = make([]mcpAppSpan, 0, len(tr.Spans))
	for _, sp := range tr.Spans {
		out.Spans = append(out.Spans, mcpAppSpan{SpanID: sp.Id, Parent: sp.Parent, Node: appview.MaskedText(sp.Node),
			Caller: appview.MaskedText(sp.GetCaller()), Peer: appview.MaskedText(sp.Peer), Name: sp.Name, Kind: sp.Kind,
			StartMS: sp.Start, DurationMS: sp.Duration, Error: sp.Error, Attributes: sp.Attributes})
	}
	out.NextCursor = reply.NextCursor
	if in.Cursor == "" {
		logs, err := s.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
			Fleet: in.Fleet, Instance: in.Instance, Kind: "logs", TraceId: tr.Id, Limit: 3, PageBytes: proto.Uint32(2048),
		})
		if err != nil {
			return nil, out, mcpErr(err)
		}
		for _, l := range logs.Lines {
			out.TraceLogs = append(out.TraceLogs, appLog(l, 320))
		}
		if tr.Error {
			sample := appTraceSample(tr)
			out.PeerErrors, err = s.peerErrors(ctx, in.FleetInstanceInput, tr, sample.Failure)
			if err != nil {
				return nil, out, mcpErr(err)
			}
		}
	}
	return nil, out, nil
}

// A database or other uninstrumented peer may have only stderr. Keep
// these lines separate from logs correlated by trace ID, and never
// attribute a line with another request's ID to this one.
func (s *service) peerErrors(ctx context.Context, in FleetInstanceInput, tr *fleetgrpc.AppTrace, failure *mcpAppSpanSample) ([]mcpAppLog, error) {
	if failure == nil || failure.Peer == "" {
		return nil, nil
	}
	for _, sp := range tr.Spans {
		if sp.Id != failure.SpanID {
			continue
		}
		end := tr.Time + int64(sp.Start+sp.Duration)
		page, err := s.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
			Fleet: in.Fleet, Instance: in.Instance, Kind: "logs", Nodes: []string{sp.Peer},
			Since: max(0, end-1000), Until: end + 1001, Level: "error", Limit: 3, PageBytes: proto.Uint32(2048),
		})
		if err != nil {
			return nil, err
		}
		var logs []mcpAppLog
		for _, l := range page.Lines {
			if l.TraceId == "" {
				logs = append(logs, appLog(l, 240))
			}
		}
		return logs, nil
	}
	return nil, nil
}
