package integration_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/portforward"
	"google.golang.org/protobuf/proto"
)

func waitApplication(t *testing.T, stream fleetgrpc.FleetService_WatchApplicationClient, view *appview.View, ready func() bool) {
	t.Helper()
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatalf("map: %v (%d nodes, %v)", err, len(view.Nodes), view.Sources)
		}
		if proto.Size(frame) >= 256<<10 || strings.Contains(frame.String(), "qa-env-marker") {
			t.Fatal("oversize frame or private data on the map")
		}
		view.Apply(frame)
		if !frame.More && view.Sources.GetHelper() == "ready" && ready() {
			return
		}
	}
}

func checkApplicationLog(t *testing.T, ctx context.Context, client fleetgrpc.FleetServiceClient, fleet, instance, node string) {
	t.Helper()
	logs, err := client.ApplicationLogs(ctx, &fleetgrpc.ApplicationLogsRequest{Fleet: fleet, Instance: instance, Node: node, Tail: 3})
	if err != nil {
		t.Fatal(err)
	}
	for {
		batch, err := logs.Recv()
		if err == io.EOF {
			t.Fatal("missing test log")
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range batch.Lines {
			if line.Node == node && strings.Contains(line.Text, "av-prov-ready") {
				return
			}
		}
	}
}

func TestApplicationNative(t *testing.T) {
	ref := os.Getenv("FLEET_NATIVE_TEST_INSTANCE")
	if ref == "" {
		t.Skip("requires 751_application_native.sh")
	}
	fleet, instance, _ := strings.Cut(ref, "/")
	ns := os.Getenv("FLEET_NATIVE_TEST_NAMESPACE")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cc, err := fleetclient.DialSocket(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	client := cc.Service()
	watch := func(ctx context.Context, contexts ...string) fleetgrpc.FleetService_WatchApplicationClient {
		t.Helper()
		stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance, Contexts: contexts})
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	view := appview.NewView(nil)
	first, leave := context.WithCancel(ctx)
	defer leave()
	waitApplication(t, watch(first), view, func() bool {
		for i := 18000; i < 18060; i++ {
			n := view.Nodes[fmt.Sprintf("process/%d", i)]
			if n == nil {
				return false
			}
			if n.Status != "running" || n.Kind != "process" || !slices.Contains(n.Published, uint32(i)) || !slices.Contains(n.Actions, "shell") || slices.Contains(n.Actions, "logs") || slices.Contains(n.Actions, "stop") {
				t.Fatalf("bad native listener: %v", n)
			}
		}
		return ns == "" || len(view.Sources.Clusters) > 0
	})
	if view.Sources.Engine != "none" || view.Sources.TelemetryDetail == "" || view.Sources.StandIn != "" || len(view.Edges) != 0 {
		t.Fatalf("native telemetry: %v", view.Sources)
	}
	t.Log("60 native listeners without an engine")
	checkApplicationPort(t, client, fleet, instance, 18000)
	leave()
	if ns != "" {
		if c := view.Sources.Clusters[0]; c.Context != "qa" || c.State != "remote" {
			t.Fatalf("context used before selection: %v", c)
		}
		view = appview.NewView(nil)
		id := "kube/qa/" + ns + "/Pod/av-prov-web"
		waitApplication(t, watch(ctx, "qa"), view, func() bool { return view.Nodes[id].GetStatus() == "running" })
		n := view.Nodes[id]
		if len(view.Sources.Clusters) == 0 || !strings.Contains(view.Sources.Clusters[0].Detail, "read-only") || n.Shell != nil || len(n.Forwardable) != 0 || slices.Contains(n.Actions, "restart") {
			t.Fatalf("read-only pod: %v", n)
		}
		checkApplicationLog(t, ctx, client, fleet, instance, id)
		t.Log("selected namespace with logs, no controls or shell")
	}
	_, err = client.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
}

func checkApplicationForward(t *testing.T, ctx context.Context, client fleetgrpc.FleetServiceClient, fleet, instance string, n *fleetgrpc.AppNode, private uint32) {
	t.Helper()
	if !slices.Contains(n.Forwardable, private) {
		t.Fatalf("unreachable service: %s", n)
	}
	forwardCtx, closeForward := context.WithTimeout(ctx, 25*time.Second)
	defer closeForward()
	fwd, err := client.ApplicationForward(forwardCtx, &fleetgrpc.ApplicationForwardRequest{
		Fleet: fleet, Instance: instance, Node: n.Id, Port: private, ActionToken: n.ActionToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	port, err := fwd.Recv()
	if err != nil {
		t.Fatal(err)
	}
	checkApplicationPort(t, client, fleet, instance, int(port.Port))
}

// A forward is useful only if the desktop can reach the instance listener.
// Try the same port-forward stream as the panel, including the outer hop
// for a service that Fleet relays to a temporary port.
func checkApplicationPort(t *testing.T, client fleetgrpc.FleetServiceClient, fleet, instance string, port int) {
	t.Helper()
	dial := portforward.NewGRPCTarget(client, fleet, instance, port, portforward.TargetOptions{})
	conn, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	timer := time.AfterFunc(15*time.Second, func() { _ = conn.Close() })
	defer timer.Stop()
	if _, err = io.WriteString(conn, "GET / HTTP/1.0\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("HTTP through port %d: %v", port, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP through port %d: %s", port, resp.Status)
	}
}
