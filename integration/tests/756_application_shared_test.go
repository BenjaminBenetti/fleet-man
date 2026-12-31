package integration_test

import (
	"context"
	"io"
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
	docker := func(name string, args ...string) string {
		t.Helper()
		cmd := append([]string{"exec", fleet + "/" + name, "--", "docker"}, args...)
		out, err := exec.CommandContext(ctx, os.Getenv("FLEET_BIN"), cmd...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s docker %v: %v: %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if os.Getenv("FLEET_ITEST_BACKEND") == "kubernetes" {
		checkSidecars(t, ctx, client, fleet, project, docker)
		return
	}
	stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: "alpha"})
	if err != nil {
		t.Fatal(err)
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

func checkSidecars(t *testing.T, ctx context.Context, client fleetgrpc.FleetServiceClient, fleet, project string, docker func(string, ...string) string) {
	group := "compose/" + project + "/"
	api := group + "api"
	instances := []string{"alpha", "beta"}
	// Leave both streams open. The two maps must resolve identical node
	// IDs to different containers, even while both histories are filling.
	streams := make(map[string]fleetgrpc.FleetService_WatchApplicationClient)
	for _, name := range instances {
		stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: name})
		if err != nil {
			t.Fatal(err)
		}
		streams[name] = stream
	}
	seen := make(map[string]bool)
	for _, name := range instances {
		ids := make(map[string]string)
		for _, service := range []string{"api", "cache", "db"} {
			id := docker(name, "compose", "ps", "-q", service)
			if id == "" || seen[id] {
				t.Fatalf("%s/%s: missing or reused container", name, service)
			}
			seen[id] = true
			ids[group+service] = id
		}
		v := appview.NewView(nil)
		waitApplication(t, streams[name], v, func() bool {
			running := 0
			for id, n := range v.Nodes {
				if ids[id] == "" || n.Status == "running" && n.GetShell().GetDockerId() != ids[id] {
					t.Fatalf("%s: unexpected container for %s", name, id)
				}
				if n.Status == "running" {
					running++
				}
			}
			return running == len(ids) && v.Sources.Engine == "own" && v.Nodes[api].GetTelemetry() && v.Sources.GetHasTraces()
		})
	}
	for _, name := range instances {
		query := func(kind string) *fleetgrpc.QueryApplicationTelemetryReply {
			t.Helper()
			r, err := client.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: fleet, Instance: name, Kind: kind})
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		logs, err := client.ApplicationLogs(ctx, &fleetgrpc.ApplicationLogsRequest{Fleet: fleet, Instance: name, Node: api, Tail: 5})
		if err != nil {
			t.Fatal(err)
		}
		var live bool
		for {
			batch, err := logs.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range batch.Lines {
				if l.Node != api || !strings.HasPrefix(l.Text, "order placed "+name+" ") {
					t.Fatalf("%s: wrong container log", name)
				}
				live = true
			}
		}
		if !live {
			t.Fatalf("%s: no container logs", name)
		}
		until := time.Now().Add(15 * time.Second)
		for {
			traces := query("traces").Traces
			for _, tr := range traces {
				if len(tr.Spans) != 1 || tr.Spans[0].Node != api || tr.Spans[0].Name != "read order "+name {
					t.Fatalf("%s: wrong trace %s", name, tr.Id)
				}
			}
			var console, exported bool
			for _, l := range query("logs").Lines {
				if l.Node != api || !strings.Contains(l.Text, " "+name+" ") {
					t.Fatalf("%s: wrong log in history", name)
				}
				console = console || strings.HasPrefix(l.Text, "order placed ")
				exported = exported || strings.HasPrefix(l.Text, "read order ")
			}
			if len(traces) > 0 && console && exported {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("%s: traces=%d, console=%t, exported=%t", name, len(traces), console, exported)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
}
