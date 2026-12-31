package integration_test

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

func TestApplicationSSH(t *testing.T) {
	port := os.Getenv("FLEET_APP_SSH_LISTENER")
	if port == "" {
		t.Skip("requires 754_application_ssh.sh")
	}
	r, ok := fleetclient.CurrentRemote()
	if !ok || r.Kind != fleetclient.RemoteSSH {
		t.Fatal("missing SSH endpoint")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cc, err := fleetclient.DialRemote(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	const fleet, instance = "av-prov-ssh", "test"
	c := cc.Service()
	stream, err := c.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance})
	if err != nil {
		t.Fatal(err)
	}
	v := appview.NewView(nil)
	id := "process/" + port
	waitApplication(t, stream, v, func() bool { return v.Nodes[id].GetStatus() == "running" })
	if n := v.Nodes[id]; n.Kind != "process" || !slices.Contains(n.Actions, "shell") || v.Sources.Engine != "none" || v.Sources.TelemetryDetail == "" {
		t.Fatalf("bad SSH map: %v, %v", n, v.Sources)
	}
	_, err = c.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	waitApplication(t, stream, v, func() bool { return v.Sources.Telemetry == "off" })
}
