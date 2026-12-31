package server

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
)

type FleetAppSummaryInput struct {
	FleetInstanceInput
	Since string `json:"since,omitempty" jsonschema:"start of the trace and log window, e.g. last 5m (default) or RFC3339"`
	Wait  bool   `json:"wait,omitempty" jsonschema:"allow up to 15s for cold discovery instead of 2s"`
}

type FleetAppSummaryOutput struct {
	mcpAppInfo
	Since              string              `json:"since"`
	ProblemNodes       []mcpAppNode        `json:"problem_nodes,omitempty"`
	FailingConnections []mcpAppConnection  `json:"failing_connections,omitempty"`
	TotalTraces        *uint32             `json:"total_traces,omitempty"`
	FailedTraces       *uint32             `json:"failed_traces,omitempty"`
	RecentFailures     []mcpAppTraceSample `json:"recent_failures,omitempty"`
	Slowest            []mcpAppTraceSample `json:"slowest,omitempty"`
	ErrorLogs          []mcpAppLog         `json:"error_logs,omitempty"`
}

// Keep examples of distinct operations. A burst of the same failed
// request should not hide every other signal in the summary.
func distinctRequests(traces []*fleetgrpc.AppTrace, seen map[string]bool) []mcpAppTraceSample {
	var out []mcpAppTraceSample
	for _, tr := range traces {
		sample := appTraceSample(tr)
		key := sample.Name
		if op := cmp.Or(sample.Failure, sample.LongestLeaf); op != nil {
			key += "\x00" + op.Node + "\x00" + op.Name + "\x00" + op.Error
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, sample)
			if len(out) == 3 {
				break
			}
		}
	}
	return out
}

func (out *FleetAppSummaryOutput) mapProblems(v *appview.View) {
	for _, id := range slices.Sorted(maps.Keys(v.Nodes)) {
		n := v.Nodes[id]
		if n.Status == "failing" || n.Status == "unhealthy" || (n.Status == "stopped" && n.GetExitCode() != 0) {
			node := appNode(n)
			node.Reason = appShort(node.Reason, 300)
			out.ProblemNodes = append(out.ProblemNodes, node)
			if len(out.ProblemNodes) == 4 {
				break
			}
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
	req := &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: in.Fleet, Instance: in.Instance, Since: since, ErrorsOnly: true, Limit: 12}
	failed, err := s.QueryApplicationTelemetry(ctx, req)
	if err != nil {
		return nil, out, mcpErr(err)
	}
	out.mcpAppInfo = appInfo(failed.Sources)
	if failed.GetTotalTraces() > 0 {
		out.TotalTraces, out.FailedTraces = failed.TotalTraces, failed.FailedTraces
		seen := make(map[string]bool)
		out.RecentFailures = distinctRequests(failed.Traces, seen)
		req.ErrorsOnly, req.Slowest = false, true
		slow, err := s.QueryApplicationTelemetry(ctx, req)
		if err != nil {
			return nil, out, mcpErr(err)
		}
		out.Slowest = distinctRequests(slow.Traces, seen)
	} else if out.Telemetry.HasTraces && out.Telemetry.Detail == "" {
		out.Telemetry.Detail = "No traces retained in this time window. Try an earlier since."
	}
	logs, err := s.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
		Fleet: in.Fleet, Instance: in.Instance, Kind: "logs", Level: "error", Since: since, Limit: 3, PageBytes: proto.Uint32(appPageBytes),
	})
	if err != nil {
		return nil, out, mcpErr(err)
	}
	for _, line := range logs.Lines {
		out.ErrorLogs = append(out.ErrorLogs, appLog(line, 320))
	}
	return nil, out, nil
}
