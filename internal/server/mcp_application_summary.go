package server

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/server/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
)

type FleetAppSummaryInput struct {
	FleetInstanceInput
	Route string `json:"route,omitempty" jsonschema:"restrict request statistics to matching routes or spans; map and error logs stay instance-wide"`
	Since string `json:"since,omitempty" jsonschema:"start of the trace and log window, e.g. last 5m (default) or RFC3339"`
	Wait  bool   `json:"wait,omitempty" jsonschema:"allow up to 15s for cold discovery instead of 2s"`
}

type FleetAppSummaryOutput struct {
	mcpAppInfo
	Since              string             `json:"since"`
	ProblemNodes       []mcpAppNode       `json:"problem_nodes,omitempty"`
	FailingConnections []mcpAppConnection `json:"failing_connections,omitempty"`
	TotalTraces        *uint32            `json:"total_traces,omitempty"`
	FailedTraces       *uint32            `json:"failed_traces,omitempty"`
	Requests           []mcpAppRequest    `json:"requests,omitempty" jsonschema:"up to five root operations, including the slowest success"`
	ErrorLogs          []mcpAppLog        `json:"error_logs,omitempty"`
	Omitted            []string           `json:"omitted,omitempty" jsonschema:"additional results and where to find them"`
}

type mcpAppRequest struct {
	mcpAppComparison
	Total          uint32             `json:"total"`
	Failed         uint32             `json:"failed"`
	SameErrors     *bool              `json:"same_errors,omitempty" jsonschema:"whether every failed trace reported the same errors by node, peer, operation and message"`
	FailureMS      []float64          `json:"failure_range_ms,omitempty" jsonschema:"minimum and maximum failed duration"`
	SuccessMS      []float64          `json:"success_range_ms,omitempty" jsonschema:"minimum and maximum successful duration"`
	LatestFailure  *mcpAppTraceSample `json:"latest_failure,omitempty"`
	SlowestSuccess *mcpAppTraceSample `json:"slowest_success,omitempty"`
}

const appComparisonNotice = " Differences are correlations in recorded traces. They do not establish cause." +
	" Others include missing observations. Attributes and peers match at the stated node." +
	" A failed span counts even if a retry succeeds. Slow compares successes only."

type mcpAppComparison struct {
	Node              string             `json:"node"`
	Name              string             `json:"name"`
	Route             string             `json:"route,omitempty" jsonschema:"HTTP route of the root span"`
	Differences       []mcpAppDifference `json:"differences,omitempty" jsonschema:"observed associations within this operation, including successes even with errors_only"`
	ComparisonLimited bool               `json:"comparison_limited,omitempty" jsonschema:"only the newest whole traces fit the comparison"`
}

type mcpAppDifference struct {
	Outcome         string  `json:"outcome" jsonschema:"failed or slow"`
	SlowAtMS        float64 `json:"slow_at_ms,omitempty" jsonschema:"minimum duration of the slow group"`
	Kind            string  `json:"kind" jsonschema:"attribute, service or peer"`
	Node            string  `json:"node,omitempty" jsonschema:"service reporting the attribute or calling the peer"`
	Attribute       string  `json:"attribute,omitempty"`
	Value           string  `json:"value"`
	Affected        uint32  `json:"affected" jsonschema:"traces with the value and outcome"`
	Total           uint32  `json:"total" jsonschema:"traces with the value"`
	OthersAffected  uint32  `json:"others_affected"`
	OthersTotal     uint32  `json:"others_total" jsonschema:"traces with no matching observation, including missing fields"`
	AffectedTraceID string  `json:"affected_trace_id" jsonschema:"example with the value and outcome"`
	OtherTraceID    string  `json:"other_trace_id" jsonschema:"example without the outcome or a matching observation"`
}

func appComparison(g *fleetgrpc.AppTraceGroup) mcpAppComparison {
	c := mcpAppComparison{Node: appNodeID(g.Node), Name: appShort(g.Name, 160), Route: appShort(g.GetRoute(), 160), ComparisonLimited: g.Comparison.GetLimited()}
	for _, d := range g.Comparison.GetDifferences() {
		c.Differences = append(c.Differences, mcpAppDifference{
			Outcome: d.Outcome, SlowAtMS: d.SlowAtMs, Kind: d.Kind, Node: d.Node, Attribute: d.Attribute, Value: d.Value,
			Affected: d.Affected, Total: d.Total, OthersAffected: d.OthersAffected, OthersTotal: d.OthersTotal,
			AffectedTraceID: d.AffectedTraceId, OtherTraceID: d.OtherTraceId,
		})
	}
	return c
}

// Keep repeated failures and routine probes from hiding a different
// operation or a slow success. The store counts once across all pages.
// Fetch at most three examples by ID, each through the same query API.
func (s *service) requestSummary(ctx context.Context, in FleetAppSummaryInput, stats *fleetgrpc.QueryApplicationTelemetryReply, snapshot *telemetry.TracePage) ([]mcpAppRequest, error) {
	example := func(id string) (*mcpAppTraceSample, error) {
		rows := stats.Traces
		if len(rows) == 0 || rows[0].Id != id {
			page, err := s.queryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
				Fleet: in.Fleet, Instance: in.Instance, TraceId: id,
			}, snapshot)
			if err != nil {
				return nil, err
			}
			rows = page.Traces
		}
		if len(rows) == 0 {
			return nil, nil // changed or evicted between queries
		}
		sample := appTraceSample(rows[0])
		if sample.Failure != nil {
			lines, more, err := s.peerErrors(ctx, in.FleetInstanceInput, rows[0], sample.Failure)
			if err != nil {
				return nil, err
			}
			sample.Failure.PeerErrors = lines
			sample.Failure.MorePeerErrors = more
		}
		return &sample, nil
	}
	var slowest *fleetgrpc.AppTraceGroup
	for _, g := range stats.GetByRoot().GetGroups() {
		if g.SlowestSuccess != "" && (slowest == nil || g.MaxSuccessMs > slowest.MaxSuccessMs) {
			slowest = g
		}
	}
	var out []mcpAppRequest
	for i, g := range stats.GetByRoot().GetGroups() {
		r := mcpAppRequest{mcpAppComparison: appComparison(g), Total: g.Total, Failed: g.Failed, SameErrors: g.SameErrors}
		if g.Failed > 0 {
			r.FailureMS = []float64{g.MinFailedMs, g.MaxFailedMs}
		}
		if g.Total > g.Failed {
			r.SuccessMS = []float64{g.MinSuccessMs, g.MaxSuccessMs}
		}
		var err error
		if i < 2 && g.LatestFailure != "" {
			r.LatestFailure, err = example(g.LatestFailure)
			if err != nil {
				return nil, err
			}
		}
		if g == slowest {
			r.SlowestSuccess, err = example(g.SlowestSuccess)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (out *FleetAppSummaryOutput) mapProblems(v *appview.View) {
	for _, id := range slices.Sorted(maps.Keys(v.Nodes)) {
		n := v.Nodes[id]
		if n.Status == "failing" || n.Status == "unhealthy" || (n.Status == "stopped" && n.GetExitCode() != 0) {
			node := appNode(n)
			node.Reason = appShort(node.Reason, 300)
			if len(out.ProblemNodes) == 4 {
				out.omit("problem nodes", "map")
				break
			}
			out.ProblemNodes = append(out.ProblemNodes, node)
		}
	}
	var failures []*fleetgrpc.AppEdge
	for _, e := range v.Edges {
		if e.GetErrors() > 0 && !e.Plumbing {
			failures = append(failures, e)
		}
	}
	slices.SortFunc(failures, func(a, b *fleetgrpc.AppEdge) int {
		return cmp.Or(cmp.Compare(b.GetErrors()*b.GetRps(), a.GetErrors()*a.GetRps()), cmp.Compare(a.Id, b.Id))
	})
	for _, e := range failures[:min(3, len(failures))] {
		out.FailingConnections = append(out.FailingConnections, appConnection(e))
	}
	if len(failures) > len(out.FailingConnections) {
		out.omit("failing connections", "map")
	}
}

func (out *FleetAppSummaryOutput) omit(what, tool string) {
	item := what + " (fleet_app_" + tool + ")"
	if !slices.Contains(out.Omitted, item) {
		out.Omitted = append(out.Omitted, item)
	}
}

// Keep the counts and the leading examples ahead of secondary evidence.
// Even the first few results can overflow a page with long service IDs.
func (out *FleetAppSummaryOutput) fit() {
	for appSize(out) > appPageBytes {
		switch {
		case len(out.ErrorLogs) > 0:
			out.omit("error logs", "logs")
			out.ErrorLogs = out.ErrorLogs[:len(out.ErrorLogs)-1]
		case len(out.FailingConnections) > 0:
			out.omit("failing connections", "map")
			out.FailingConnections = out.FailingConnections[:len(out.FailingConnections)-1]
		case len(out.ProblemNodes) > 0:
			out.omit("problem nodes", "map")
			out.ProblemNodes = out.ProblemNodes[:len(out.ProblemNodes)-1]
		case len(out.Requests) > 1:
			out.omit("other operations", "traces")
			out.Requests = out.Requests[:len(out.Requests)-1]
		case len(out.Requests) == 1 && len(out.Requests[0].Differences) > 1:
			out.omit("more differences", "traces")
			r := &out.Requests[0]
			r.Differences = r.Differences[:len(r.Differences)-1]
		case len(out.Requests) == 1 && out.Requests[0].SlowestSuccess != nil:
			out.omit("slowest success", "traces")
			out.Requests[0].SlowestSuccess = nil
		case len(out.Requests) == 1 && out.Requests[0].LatestFailure != nil:
			out.omit("failure example", "traces")
			out.Requests[0].LatestFailure = nil
		default:
			return
		}
	}
}

func (s *service) mcpAppSummary(ctx context.Context, _ *mcp.CallToolRequest, in FleetAppSummaryInput) (*mcp.CallToolResult, FleetAppSummaryOutput, error) {
	var out FleetAppSummaryOutput
	since, err := appTime("since", cmp.Or(in.Since, "last 5m"), time.Now())
	if err != nil {
		return nil, out, err
	}
	v, err := s.appSnapshot(ctx, in.FleetInstanceInput, in.Wait)
	if err != nil {
		return nil, out, err
	}
	out.Since = appTimestamp(since)
	out.mapProblems(v)
	var snapshot telemetry.TracePage
	stats, err := s.queryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
		Fleet: in.Fleet, Instance: in.Instance, Since: since, Text: in.Route, RouteOnly: proto.Bool(true), Limit: 1, GroupByRoot: proto.Bool(true),
	}, &snapshot)
	if err != nil {
		return nil, out, mcpAppErr(err)
	}
	out.mcpAppInfo = appInfo(stats.Sources)
	if stats.GetMatchingTraces() > 0 {
		out.TotalTraces, out.FailedTraces = stats.MatchingTraces, stats.MatchingFailedTraces
		out.Requests, err = s.requestSummary(ctx, in, stats, &snapshot)
		if err != nil {
			return nil, out, mcpAppErr(err)
		}
		var shown uint32
		for _, r := range out.Requests {
			shown += r.Total
			if len(r.Differences) != 0 && out.Notice == appDataNotice {
				out.Notice += appComparisonNotice
			}
		}
		if shown < stats.GetMatchingTraces() {
			out.omit("other operations", "traces")
		}
	} else if out.Telemetry.HasTraces && out.Telemetry.Detail == "" {
		out.Telemetry.Detail = "No matching traces retained. Try an earlier since or a broader route."
	}
	var more bool
	out.ErrorLogs, more, err = s.appErrorPreview(ctx, in.FleetInstanceInput, since, 0, "")
	if err != nil {
		return nil, out, mcpAppErr(err)
	}
	if more {
		out.omit("error logs", "logs")
	}
	out.fit()
	return nil, out, nil
}
