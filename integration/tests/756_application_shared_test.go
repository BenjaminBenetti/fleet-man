package integration_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

func TestApplicationSharedEngine(t *testing.T) {
	fleet, project := os.Getenv("FLEET_SHARED_TEST_FLEET"), os.Getenv("FLEET_SHARED_TEST_PROJECT")
	if fleet == "" || project == "" {
		t.Skip("requires 756_application_shared.sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cc, err := fleetclient.DialSocket(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	client := cc.Service()
	stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	docker := func(name string, args ...string) string {
		t.Helper()
		cmd := append([]string{"exec", fleet + "/" + name, "--", "docker"}, args...)
		out, err := exec.CommandContext(ctx, os.Getenv("FLEET_BIN"), cmd...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s docker %v: %v: %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	v := appview.NewView(nil)
	group := "compose/" + project + "/"
	check := func(state string) {
		t.Helper()
		for {
			frame, err := stream.Recv()
			if err != nil {
				t.Fatalf("waiting for %s: %v, last sources %v", state, err, v.Sources)
			}
			if strings.Contains(frame.String(), project+"-other") {
				t.Fatal("foreign project in application frame")
			}
			v.Apply(frame)
			for _, e := range v.Edges {
				if e.Source != "declared" {
					t.Fatalf("observed a shared socket or trace: %v", e)
				}
			}
			if !frame.More && v.Nodes[group+"api"].GetStatus() == "running" && v.Sources.GetTelemetry() == state {
				for _, name := range []string{"db", "cache"} {
					if got := v.Nodes[group+name].GetStatus(); got != "running" {
						t.Fatalf("service %s without its own bind: got %q, want running", name, got)
					}
				}
				break
			}
		}
		for _, kind := range []string{"traces", "logs"} {
			r, err := client.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
				Fleet: fleet, Instance: "alpha", Kind: kind,
			})
			if err != nil || len(r.Traces)+len(r.Lines) != 0 || r.Sources.GetTelemetry() != state {
				t.Fatalf("unexpected shared history: %v, %v", r, err)
			}
			for _, s := range []*fleetgrpc.AppSources{v.Sources, r.Sources} {
				if s.Engine != "shared" || s.StandIn != "" || s.GetWaiting() || s.GetHasTraces() ||
					state != "off" && s.TelemetryDetail != appview.SharedTelemetryDetail {
					t.Fatalf("unexpected shared source: %v", s)
				}
			}
		}
		if docker("alpha", "ps", "-aq", "--filter", "label=io.fleet.application.tap") != "" {
			t.Fatal("started a telemetry helper on a shared engine")
		}
	}
	toggle := func(enabled bool) {
		t.Helper()
		_, err := client.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{
			Fleet: fleet, Instance: "alpha", Enabled: enabled,
		})
		if err != nil {
			t.Fatal(err)
		}
		if enabled {
			check("none-seen")
		} else {
			check("off")
		}
	}
	received := func(sender string) {
		t.Helper()
		until := time.Now().Add(20 * time.Second)
		for time.Now().Before(until) {
			log := docker("alpha", "compose", "logs", "receiver")
			if strings.Contains(log, "received /"+sender+"/v1/traces") && strings.Contains(log, "received /"+sender+"/v1/logs") {
				t.Log("real collector received traces and logs from", sender)
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("no exports from %s", sender)
	}
	check("none-seen") // no collector yet
	docker("alpha", "compose", "up", "-d", "receiver")
	received("alpha")
	docker("beta", "compose", "up", "-d")
	received("beta")
	toggle(false)
	toggle(true)
	docker("beta", "compose", "-f", "joined.yaml", "up", "-d", "--force-recreate")
	received("joined")
	docker("beta", "compose", "down", "-t", "0")
	toggle(false)
}
