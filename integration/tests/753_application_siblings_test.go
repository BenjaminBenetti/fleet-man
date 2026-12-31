package integration_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestApplicationSiblings(t *testing.T) {
	ref, project := os.Getenv("FLEET_SIBLING_INSTANCE"), os.Getenv("FLEET_SIBLING_PROJECT")
	if ref == "" || project == "" {
		t.Skip("requires 753_application_siblings.sh")
	}
	fleet, instance, _ := strings.Cut(ref, "/")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	r, ok := fleetclient.CurrentRemote()
	if !ok || r.Kind != fleetclient.RemoteGateway {
		t.Fatal("missing gateway")
	}
	cc, err := fleetclient.DialRemote(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	client := cc.Service()
	if os.Getenv("FLEET_ITEST_BACKEND") == "kubernetes" {
		checkNeighbor(t, ctx, client, fleet, instance, project)
		return
	}
	stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance})
	if err != nil {
		t.Fatal(err)
	}
	v := appview.NewView(nil)
	id := "compose/" + project + "/web"
	if instance == "host" {
		id = "host/" + id
	}
	wait := func(state string) {
		t.Helper()
		waitApplication(t, stream, v, func() bool { return v.Nodes[id].GetStatus() == state })
		if len(v.Nodes) != 1 || v.Sources.Engine != "shared" || v.Sources.StandIn != "" || len(v.Edges) > 0 {
			t.Fatalf("wrong sibling sources: %v (%d nodes)", v.Sources, len(v.Nodes))
		}
	}
	wait("running")
	n := v.Nodes[id]
	mounted := instance == "mounted" || instance == "joined"
	if !strings.Contains(v.Sources.TelemetryDetail, "shared") || mounted != slices.Contains(n.Actions, "shell") {
		t.Fatalf("wrong permissions: %v, %v", v.Sources, n.Actions)
	}
	if mounted && n.GetShell().GetDockerSocket() != "host" {
		t.Fatal("the terminal would miss the mounted Docker socket")
	}
	if !mounted && !strings.Contains(v.Sources.Detail, "shell") {
		t.Fatalf("missing shell explanation: %s", v.Sources.Detail)
	}
	checkEmpty := func(want string) {
		t.Helper()
		for _, kind := range []string{"logs", "traces"} {
			r, err := client.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Kind: kind})
			if err != nil || r.Sources.GetTelemetry() != want || len(r.Lines) != 0 || len(r.Traces) != 0 || strings.Contains(r.String(), "qa-env-marker") || proto.Size(r) >= 256<<10 {
				t.Fatalf("unexpected %s on shared engine: %v", kind, err)
			}
		}
	}
	checkEmpty("none-seen")
	checkApplicationLog(t, ctx, client, fleet, instance, id)
	checkApplicationForward(t, ctx, client, fleet, instance, n, 8080)
	for _, step := range []struct{ action, state string }{{"stop", "stopped"}, {"start", "running"}} {
		_, err = client.ApplicationAction(ctx, &fleetgrpc.ApplicationActionRequest{Fleet: fleet, Instance: instance, Target: id, Action: step.action, ActionToken: v.Nodes[id].ActionToken})
		if err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		wait(step.state)
	}
	_, err = client.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	waitApplication(t, stream, v, func() bool { return v.Sources.Telemetry == "off" })
	checkEmpty("off")
}

func checkNeighbor(t *testing.T, ctx context.Context, client fleetgrpc.FleetServiceClient, fleet, instance, pod string) {
	t.Helper()
	id := "kube/qa/" + os.Getenv("FLEET_ITEST_NAMESPACE") + "/Pod/" + pod
	for _, selected := range []bool{false, true} {
		watch, stop := context.WithCancel(ctx)
		req := &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance}
		if selected {
			req.Contexts = []string{"qa"}
		}
		stream, err := client.WatchApplication(watch, req)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		v := appview.NewView(nil)
		waitApplication(t, stream, v, func() bool {
			return len(v.Sources.Clusters) == 1 && (!selected || v.Nodes[id].GetStatus() == "running")
		})
		c := v.Sources.Clusters[0]
		if c.Context != "qa" || v.Sources.Engine != "none" || !strings.Contains(v.Sources.TelemetryDetail, "container engine") {
			t.Fatalf("wrong pod sources: %v", v.Sources)
		}
		if !selected {
			if c.State != "remote" || len(v.Nodes) != 0 {
				t.Fatalf("used the namespace before opt-in: %v, %d nodes", c, len(v.Nodes))
			}
		} else {
			n := v.Nodes[id]
			if c.State != "on" || !strings.Contains(c.Detail, "read-only") || !strings.Contains(c.Detail, "pods/log") ||
				!strings.Contains(c.Detail, "pods/exec") || !strings.Contains(c.Detail, "list and watch") ||
				n.Shell != nil || len(n.Forwardable) != 0 || slices.ContainsFunc(n.Actions, func(a string) bool { return a != "set-kind" }) {
				t.Fatalf("list-only context: %v, %v", c, n)
			}
		}
		logs, err := client.ApplicationLogs(ctx, &fleetgrpc.ApplicationLogsRequest{Fleet: fleet, Instance: instance, Node: id, Tail: 1})
		if err == nil {
			_, err = logs.Recv()
		}
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("unexpected neighbor log access (selected=%t): %v", selected, err)
		}
		stop()
	}
}
