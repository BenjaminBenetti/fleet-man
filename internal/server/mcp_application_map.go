package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type FleetAppMapInput struct {
	FleetInstanceInput
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum nodes and connections per page, 1 to 50 (default 20 each)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from the previous page"`
	Wait   bool   `json:"wait,omitempty" jsonschema:"allow up to 15s for cold discovery instead of 2s"`
}

type FleetAppMapOutput struct {
	mcpAppInfo
	NodeCount       int                `json:"node_count"`
	ConnectionCount int                `json:"connection_count"`
	Nodes           []mcpAppNode       `json:"nodes"`
	Connections     []mcpAppConnection `json:"connections"`
	NextCursor      string             `json:"next_cursor,omitempty"`
}

type mcpAppNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind,omitempty"`
	Product   string `json:"product,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	ExitCode  *int32 `json:"exit_code,omitempty"`
	Restarts  uint32 `json:"restarts,omitempty"`
	Telemetry bool   `json:"telemetry,omitempty" jsonschema:"recently sent telemetry"`
}

type mcpAppConnection struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	Source    string   `json:"source"`
	RPS       *float64 `json:"rps,omitempty"`
	ErrorRate *float64 `json:"error_rate,omitempty" jsonschema:"fraction of observed calls that failed"`
	P50       *float64 `json:"p50_ms,omitempty"`
	P95       *float64 `json:"p95_ms,omitempty"`
	Plumbing  bool     `json:"plumbing,omitempty" jsonschema:"carries telemetry to a collector"`
}

func appNode(n *fleetgrpc.AppNode) mcpAppNode {
	return mcpAppNode{ID: appNodeID(n.Id), Name: appShort(appview.MaskedText(n.Name), 512), Kind: appShort(appview.MaskedText(n.Kind), 64),
		Product: appShort(appview.MaskedText(n.Product), 64), Status: appShort(appview.MaskedText(n.Status), 64), Reason: appShort(appview.MaskedText(cmp.Or(n.Reason, n.Cause)), 1024),
		ExitCode: n.ExitCode, Restarts: n.GetRestarts(), Telemetry: n.GetTelemetry()}
}

func appConnection(e *fleetgrpc.AppEdge) mcpAppConnection {
	return mcpAppConnection{From: appNodeID(e.From), To: appNodeID(e.To), Source: appShort(appview.MaskedText(e.Source), 32),
		RPS: e.Rps, ErrorRate: e.Errors, P50: e.P50, P95: e.P95, Plumbing: e.Plumbing}
}

// The published view is immutable. Join only until the first complete
// snapshot and never select remote Kubernetes contexts on a reader's behalf.
func (s *service) appSnapshot(ctx context.Context, in FleetInstanceInput, wait bool) (*appview.View, error) {
	if err := in.validateApp(); err != nil {
		return nil, err
	}
	inst, err := resolveServerInstance(in.Fleet, in.Instance)
	if err != nil {
		return nil, mcpAppErr(err)
	}
	h := s.applications
	key := applicationKey{in.Fleet, in.Instance}
	v, err := h.join(s.bgCtx, key, inst, nil, false)
	if err != nil {
		return nil, mcpAppErr(err)
	}
	defer v.leave()
	timeout := 2 * time.Second
	if wait {
		timeout = 15 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		expired := false
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-v.w.ctx.Done():
			return nil, errors.New("application instance changed. Try again")
		case <-v.wake:
		case <-timer.C:
			expired = true
		}
		h.mu.Lock()
		view := *v.w.view
		view.Sources = h.querySourcesLocked(key, inst, view.Sources)
		h.mu.Unlock()
		if expired || view.Sources.Helper != "starting" {
			return &view, nil
		}
	}
}

// Bind positions to the ordered IDs, never to changing metrics. Reject
// a changed map rather than silently skipping nodes, and don't put raw
// helper output in a cursor.
var appMapSeed = maphash.MakeSeed()

func mapCursor(in FleetInstanceInput, nodes, edges []string, n, e int) string {
	var h maphash.Hash
	h.SetSeed(appMapSeed)
	fmt.Fprintf(&h, "%s/%s/%d/%d/%d/", in.Fleet, in.Instance, n, e, len(nodes))
	for _, ids := range [][]string{nodes, edges} {
		for _, id := range ids {
			h.WriteString(id)
			h.WriteByte(0)
		}
	}
	return fmt.Sprintf("%d.%d.%x", n, e, h.Sum64())
}

func mapRows[T any, O any](ids []string, byID map[string]T, pos, limit int, convert func(T) O) ([]O, int) {
	rows := make([]O, 0, min(limit, len(ids)-pos))
	left := appRowBytes / 2
	for _, id := range ids[pos:] {
		row := convert(byID[id])
		size := appSize(row) + 1
		if len(rows) > 0 && size > left {
			break
		}
		rows = append(rows, row)
		left -= size
		if len(rows) == limit {
			break
		}
	}
	return rows, pos + len(rows)
}

func (s *service) mcpAppMap(ctx context.Context, _ *mcp.CallToolRequest, in FleetAppMapInput) (*mcp.CallToolResult, FleetAppMapOutput, error) {
	var out FleetAppMapOutput
	limit, err := appLimit(in.Limit, 20, 50)
	if err != nil {
		return nil, out, err
	}
	v, err := s.appSnapshot(ctx, in.FleetInstanceInput, in.Wait)
	if err != nil {
		return nil, out, err
	}
	nodes, edges := slices.Sorted(maps.Keys(v.Nodes)), slices.Sorted(maps.Keys(v.Edges))
	out.mcpAppInfo = appInfo(v.Sources)
	out.NodeCount, out.ConnectionCount = len(nodes), len(edges)
	var n, e int
	if in.Cursor != "" {
		a, b, _ := strings.Cut(in.Cursor, ".")
		b, _, _ = strings.Cut(b, ".")
		n, _ = strconv.Atoi(a)
		e, _ = strconv.Atoi(b)
		if n < 0 || n > len(nodes) || e < 0 || e > len(edges) || mapCursor(in.FleetInstanceInput, nodes, edges, n, e) != in.Cursor {
			return nil, out, errors.New("invalid cursor or application map changed. Run fleet_app_map again")
		}
	}
	out.Nodes, n = mapRows(nodes, v.Nodes, n, int(limit), appNode)
	out.Connections, e = mapRows(edges, v.Edges, e, int(limit), appConnection)
	if n < len(nodes) || e < len(edges) {
		out.NextCursor = mapCursor(in.FleetInstanceInput, nodes, edges, n, e)
	}
	return nil, out, nil
}
