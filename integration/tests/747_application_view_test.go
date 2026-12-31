package integration_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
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

// The companion script creates an isolated instance with Docker outside
// Docker and writes its Compose file. Use the daemon it already started.
func TestApplicationView(t *testing.T) {
	ref, project := os.Getenv("FLEET_APP_TEST_INSTANCE"), os.Getenv("FLEET_APP_TEST_PROJECT")
	if ref == "" || project == "" {
		t.Skip("requires 747_application_view.sh")
	}
	fleet, instance, _ := strings.Cut(ref, "/")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cc, err := fleetclient.DialSocket(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	client := cc.Service()
	// Agents can query before a viewer opens. Validate filters even
	// without a history, and leave first open to WatchApplication.
	q := &fleetgrpc.QueryApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Kind: "logs", Level: "typo"}
	if _, err := client.QueryApplicationTelemetry(ctx, q); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "level") {
		t.Fatalf("invalid log level before first open: %v", err)
	}
	q.Level = "info"
	if r, err := client.QueryApplicationTelemetry(ctx, q); err != nil || r.GetSources().GetHelper() != "" || r.GetSources().GetTelemetryDetail() == "" {
		t.Fatalf("expected an unopened application: %v, %v", r, err)
	}
	stream, err := client.WatchApplication(ctx, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance})
	if err != nil {
		t.Fatal(err)
	}
	v := appview.NewView(nil)
	group := "compose/" + project
	worker := group + "/worker"
	node := func(service string) *fleetgrpc.AppNode { return v.Nodes[group+"/"+service] }
	first := true
	wait := func(step string, ready func() bool) {
		t.Helper()
		timer := time.AfterFunc(45*time.Second, cancel)
		defer timer.Stop()
		for {
			f, err := stream.Recv()
			if err != nil {
				t.Fatalf("%s: %v, sources %v, nodes %v", step, err, v.Sources, v.Nodes)
			}
			if (first && !f.Snapshot) || proto.Size(f) >= 256<<10 || strings.Contains(f.String(), "qa-env-marker") || strings.Contains(f.String(), "qa-argv-marker") {
				t.Fatal("malformed map frame, environment, argv or another instance's container on the wire")
			}
			first = false
			v.Apply(f)
			if f.More {
				continue
			}
			if v.Sources.GetHelper() == "failed" {
				t.Fatalf("%s: %s", step, v.Sources.Detail)
			}
			if ready() {
				t.Log(step)
				return
			}
		}
	}
	action := func(name, target string) {
		t.Helper()
		_, err := client.ApplicationAction(ctx, &fleetgrpc.ApplicationActionRequest{Fleet: fleet, Instance: instance, Action: name, Target: target})
		if err != nil {
			t.Fatalf("%s %s: %v", name, target, err)
		}
	}
	compose := func(args ...string) string {
		t.Helper()
		argv := append([]string{"exec", ref, "--", "docker", "compose"}, args...)
		out, err := exec.CommandContext(ctx, os.Getenv("FLEET_BIN"), argv...).CombinedOutput()
		if err != nil {
			t.Fatalf("compose %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Compare against the engine, independently of the watch and its ids.
	check := func(state string, exit int) {
		t.Helper()
		ps := compose("ps", "-a", "--format", "{{.Service}} {{.State}} {{.ExitCode}}")
		want := fmt.Sprintf("worker %s %d", state, exit)
		if !slices.Contains(strings.Split(ps, "\n"), want) {
			t.Fatalf("want %q in compose ps, got %q", want, ps)
		}
	}
	running := func() bool {
		return node("worker").GetStatus() == "running" && node("web").GetProduct() == "nginx" &&
			node("debug").GetStatus() == "absent" && node("seed").GetStatus() == "completed"
	}
	down := func() bool {
		return v.Groups[group].GetCanForget() && node("worker").GetStatus() == "stopped" &&
			node("web").GetStatus() == "stopped" && node("debug").GetStatus() == "absent"
	}
	wait("Compose file discovered", func() bool { return v.Allows("start-file", "compose.yaml") })
	wantEngine := "shared"
	if os.Getenv("FLEET_ITEST_BACKEND") == "kubernetes" {
		wantEngine = "own" // The pod has its own fleet-docker sidecar.
	}
	if v.Sources.Engine != wantEngine {
		t.Fatalf("expected %q engine: %v", wantEngine, v.Sources)
	}
	action("start-file", "compose.yaml")
	wait("up with a failed health check", func() bool { return running() && node("web").GetStatus() == "unhealthy" })
	if web := node("web"); web.Cause != "Health check 503" || !strings.Contains(web.Reason, "GET /healthz returned 503 password=qa-health-marker") {
		t.Fatalf("health check output changed: %v", web)
	}
	check("running", 0)
	if !strings.Contains(node("debug").Reason, "tools") || node("worker").Shell.GetDockerId() == "" {
		t.Fatal("missing profile or shell handle")
	}
	var deps []string
	for _, e := range v.Edges {
		if e.From == worker && e.Source == "declared" {
			deps = append(deps, e.To)
		}
	}
	if len(deps) != 2 || !slices.Contains(deps, group+"/web") || !slices.Contains(deps, group+"/seed") {
		t.Fatalf("depends_on: %v", deps)
	}

	follow, stop := context.WithTimeout(ctx, 60*time.Second)
	defer stop()
	logs, err := client.ApplicationLogs(follow, &fleetgrpc.ApplicationLogsRequest{Fleet: fleet, Instance: instance, Node: worker, Tail: 10, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	readStart := func() {
		t.Helper()
		var started, password bool
		for !started || !password {
			batch, err := logs.Recv()
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range batch.Lines {
				if line.Node != worker || line.Time == 0 || strings.Contains(line.Text, "qa-env-marker") || strings.Contains(line.Text, "qa-argv-marker") {
					t.Fatal("invalid log line or container metadata in the log")
				}
				started = started || line.Text == "started"
				password = password || line.Text == "password=qa-log-marker"
			}
		}
	}
	readStart()
	compose("exec", "-T", "worker", "touch", "/tmp/crash")
	wait("crash", func() bool { return node("worker").GetStatus() == "failing" && node("worker").GetExitCode() == 17 })
	check("exited", 17)
	action("start", worker)
	wait("start", running)
	readStart() // one subscription, even across the crash
	stop()
	before := node("worker").GetSince()
	action("restart", worker)
	wait("restart", func() bool { return running() && node("worker").GetSince() > before })
	action("stop", worker)
	wait("stop", func() bool { return node("worker").GetStatus() == "stopped" })
	check("exited", 0)
	compose("down", "-t", "1")
	wait("down, with stopped and never-started services", down)
	if ps := compose("ps", "-a", "-q"); ps != "" {
		t.Fatalf("compose down left %s", ps)
	}
	// No container id remains. Starting the remembered service must use
	// its verified Compose files and bring its dependencies back as well.
	action("start", worker)
	wait("up again at the same ids", running)
	check("running", 0)
	compose("down", "-t", "1")
	wait("second down", down)
	action("forget", group)
	wait("forgotten", func() bool { return v.Groups[group] == nil && node("worker") == nil })
	// The companion script expects the helper to exit after the last
	// viewer. Explicitly turn off the background collector first.
	if _, err := client.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{Fleet: fleet, Instance: instance}); err != nil {
		t.Fatal(err)
	}
	r, err := client.QueryApplicationTelemetry(ctx, q)
	if err != nil || r.GetSources().GetTelemetry() != "off" || strings.Contains(r.String(), "qa-env-marker") || strings.Contains(r.String(), "qa-argv-marker") {
		t.Fatal("unexpected telemetry status or container metadata after switching off", err)
	}
	for _, line := range r.Lines {
		if line.Node == worker && strings.HasPrefix(line.Text, "password=") && line.Text != "password=qa-log-marker" {
			t.Fatalf("retained log changed: %q", line.Text)
		}
	}
}
