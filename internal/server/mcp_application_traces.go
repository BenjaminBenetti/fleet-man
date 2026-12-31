package server

import (
	"context"
	"errors"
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
	Traces         []mcpAppTraceSample `json:"traces"`
	NextCursor     string              `json:"next_cursor,omitempty"`
}

type mcpAppTraceSample struct {
	TraceID     string            `json:"trace_id"`
	Time        string            `json:"time"`
	Name        string            `json:"name"`
	DurationMS  float64           `json:"duration_ms"`
	Error       bool              `json:"error"`
	Failure     *mcpAppSpanSample `json:"failure,omitempty"`
	LongestLeaf *mcpAppSpanSample `json:"longest_leaf,omitempty"`
	MoreSpans   bool              `json:"more_spans,omitempty" jsonschema:"only part of the trace was sampled; fleet_app_trace reads all pages"`
}

type mcpAppSpanSample struct {
	SpanID     string  `json:"span_id"`
	Node       string  `json:"node"`
	Peer       string  `json:"peer,omitempty"`
	Name       string  `json:"name"`
	DurationMS float64 `json:"duration_ms"`
	Error      string  `json:"error,omitempty"`
}

func appShort(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

func appSpanSample(sp *fleetgrpc.AppSpan) *mcpAppSpanSample {
	return &mcpAppSpanSample{SpanID: sp.Id, Node: appview.MaskedText(sp.Node), Peer: appview.MaskedText(sp.Peer),
		Name: appShort(sp.Name, 160), DurationMS: sp.Duration, Error: appShort(sp.Error, 240)}
}

// A failed downstream operation can be obscured by a series of HTTP
// failures passed back to the caller. Prefer the end of the observed
// failure chain. Leaf times describe individual operations, not the sum
// of nested calls. Neither selection assumes a complete or acyclic trace.
func appTraceSample(t *fleetgrpc.AppTrace) mcpAppTraceSample {
	out := mcpAppTraceSample{TraceID: t.Id, Time: appTimestamp(t.Time), Name: appShort(t.Name, 160),
		DurationMS: t.Duration, Error: t.Error, MoreSpans: t.MoreSpans}
	parents := make(map[string]bool)
	for _, span := range t.Spans {
		if span.Parent != "" {
			parents[span.Parent] = true
		}
	}
	var failure, leaf *fleetgrpc.AppSpan
	for _, span := range t.Spans {
		if !parents[span.Id] && (leaf == nil || span.Duration > leaf.Duration) {
			leaf = span
		}
		if span.Error != "" && (failure == nil || parents[failure.Id] && !parents[span.Id] ||
			parents[failure.Id] == parents[span.Id] && span.Duration > failure.Duration) {
			failure = span
		}
	}
	if failure != nil {
		out.Failure = appSpanSample(failure)
	}
	if leaf != nil && leaf != failure && len(t.Spans) > 1 {
		out.LongestLeaf = appSpanSample(leaf)
	}
	return out
}

func (s *service) mcpAppTraces(ctx context.Context, _ *mcp.CallToolRequest, in FleetAppTracesInput) (*mcp.CallToolResult, FleetAppTracesOutput, error) {
	var out FleetAppTracesOutput
	req, anchor, err := in.request("traces")
	if err != nil {
		return nil, out, err
	}
	if in.Service != "" {
		req.Nodes, err = s.appNodes(in.FleetInstanceInput, []string{in.Service})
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
	if reply.GetTotalTraces() != 0 || reply.Sources.GetHasTraces() {
		out.TotalTraces, out.FailedTraces, out.MatchingTraces = reply.TotalTraces, reply.FailedTraces, reply.MatchingTraces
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
	return nil, out, nil
}
