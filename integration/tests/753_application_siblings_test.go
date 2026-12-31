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
	if !strings.Contains(v.Sources.TelemetryDetail, "shared") || (instance == "mounted") != slices.Contains(n.Actions, "shell") {
		t.Fatalf("wrong permissions: %v, %v", v.Sources, n.Actions)
	}
	checkApplicationLog(t, ctx, client, fleet, instance, id)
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
}
