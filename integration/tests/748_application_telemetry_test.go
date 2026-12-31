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
	"google.golang.org/protobuf/proto"
)

func TestApplicationTelemetryLifecycle(t *testing.T) {
	ref, project := os.Getenv("FLEET_TELEMETRY_TEST_INSTANCE"), os.Getenv("FLEET_TELEMETRY_PROJECT")
	if ref == "" || project == "" {
		t.Skip("requires 748_application_telemetry.sh")
	}
	fleet, instance, _ := strings.Cut(ref, "/")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cc, err := fleetclient.DialSocket(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	client := cc.Service()
	group := "compose/" + project + "/"
	api := group + "api"
	phase := os.Getenv("FLEET_TELEMETRY_PHASE")
	engine := "docker"
	if os.Getenv("FLEET_TELEMETRY_ENGINE") == "podman" {
		engine = "podman"
	}
	runEngine := func(args ...string) ([]byte, error) {
		if engine == "docker" && phase == "rootless" {
			args = append([]string{"--host=unix:///run/user/1000/docker.sock"}, args...)
		}
		cmd := append([]string{"exec", ref, "--", engine}, args...)
		return exec.CommandContext(ctx, os.Getenv("FLEET_BIN"), cmd...).CombinedOutput()
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := runEngine(args...)
		if err != nil {
			t.Fatalf("%s %v failed: %v: %s", engine, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	compose := func(args ...string) string {
		t.Helper()
		return docker(append([]string{"compose", "-p", project}, args...)...)
	}
	wait := func(step string, ready func() bool) {
		t.Helper()
		end := time.Now().Add(35 * time.Second)
		for !ready() {
			if time.Now().After(end) {
				t.Fatal(step + " timed out")
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Log(step)
	}
	check := func(msg proto.Message) {
		t.Helper()
		b, err := proto.Marshal(msg)
		if err != nil || len(b) > 256<<10 || strings.Contains(string(b), "qa-header-secret") {
			t.Fatal("invalid telemetry frame or container header configuration on the wire")
		}
	}
	noHelpers := func() bool { return docker("ps", "-a", "-q", "--filter", "label=io.fleet.application.tap") == "" }
	noCapture := func() bool {
		if os.Getenv("FLEET_ITEST_BACKEND") != "kubernetes" {
			return noHelpers()
		}
		// An open map can still sample connections in the sidecar.
		// Allow only that one networkless reader, never a tap or receiver.
		helpers := docker("ps", "-a", "--no-trunc", "--format", "{{.Networks}} {{.Command}}", "--filter", "label=io.fleet.application.tap")
		return helpers == "" || helpers == `none "/fleet appview sockets"`
	}
	query := func(kind, id string, since int64) *fleetgrpc.QueryApplicationTelemetryReply {
		t.Helper()
		r, err := client.QueryApplicationTelemetry(ctx, &fleetgrpc.QueryApplicationTelemetryRequest{
			Fleet: fleet, Instance: instance, Kind: kind, Since: since, Nodes: []string{api}, Text: "order", TraceId: id, Limit: 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		check(r)
		return r
	}
	fresh := func(step string) string {
		t.Helper()
		since := time.Now().UnixMilli()
		var id string
		wait(step, func() bool {
			r := query("traces", "", since)
			if len(r.Traces) == 0 || r.Sources.Telemetry != "receiving" || !r.Sources.GetHasTraces() || r.Sources.GetWaiting() {
				return false
			}
			if r.GetTotalTraces() < uint32(len(r.Traces)) || r.GetMatchingTraces() != r.GetTotalTraces() || r.FailedTraces == nil || r.GetFailedTraces() != 0 {
				t.Fatal("inconsistent trace counts", r)
			}
			tr := r.Traces[len(r.Traces)-1]
			if len(tr.Spans) != 1 || tr.Spans[0].Peer != group+"db" || tr.Spans[0].Node != api || len(tr.Id) != 32 {
				t.Fatalf("trace %v", tr)
			}
			attrs := tr.Spans[0].Attributes
			if attrs["authorization"] != "qa-trace-secret" || attrs["password"] != "qa-span-secret" ||
				attrs["url.full"] != "http://tester:qa-url-secret@db:8080/Orders?id=123&token=AbC#total" ||
				attrs["db.statement"] != "SELECT * FROM users WHERE password = 'qa-sql-secret' AND id = 123" {
				t.Fatalf("span attributes changed: %v", attrs)
			}
			lines := query("logs", tr.Id, since).Lines
			var console, otlp bool
			for _, line := range lines {
				if line.TraceId != tr.Id {
					t.Fatal("unrelated log line")
				}
				console = console || line.Level == "info" && line.Text == "order placed trace_id="+tr.Id+" token=qa-console-secret"
				otlp = otlp || line.Level == "warn" && line.Text == "read order password=qa-log-secret"
			}
			id = tr.Id
			return len(lines) == 2 && console && otlp
		})
		return id
	}
	set := func(on bool) {
		t.Helper()
		if _, err := client.SetApplicationTelemetry(ctx, &fleetgrpc.SetApplicationTelemetryRequest{Fleet: fleet, Instance: instance, Enabled: on}); err != nil {
			t.Fatal(err)
		}
	}
	view := func(step string, ready func(*appview.View) bool) {
		t.Helper()
		watch, stop := context.WithTimeout(ctx, 40*time.Second)
		defer stop()
		stream, err := client.WatchApplication(watch, &fleetgrpc.WatchApplicationRequest{Fleet: fleet, Instance: instance})
		if err != nil {
			t.Fatal(err)
		}
		v := appview.NewView(nil)
		for {
			frame, err := stream.Recv()
			if err != nil {
				t.Fatalf("%s: %v, sources %v, edges %v", step, err, v.Sources, v.Edges)
			}
			check(frame)
			v.Apply(frame)
			if !frame.More && ready(v) {
				t.Log(step)
				return
			}
		}
	}
	endpoint := "http://tester:qa-endpoint-secret@receiver:4318"
	if phase == "rootless" || phase == "sidecar" {
		endpoint = "http://receiver:4318"
	}
	standIn := func(v *appview.View) bool {
		return v.Sources.Telemetry == "receiving" && v.Sources.StandIn == endpoint &&
			v.Sources.TelemetryDetail == "" && v.Nodes[api].GetTelemetry()
	}
	offSockets := func(cache bool) func(*appview.View) bool {
		return func(v *appview.View) bool {
			if v.Sources.Helper != "ready" || v.Sources.Telemetry != "off" || v.Sources.StandIn != "" || v.Nodes[api].GetTelemetry() {
				return false
			}
			var db, connected bool
			for _, edge := range v.Edges {
				if edge.Source == "traces" || edge.Rps != nil || edge.Errors != nil || edge.P50 != nil || edge.P95 != nil {
					t.Fatal("measured edge while off", edge)
				}
				if edge.Source == "sockets" && edge.From == api {
					db = db || edge.To == group+"db"
					connected = connected || edge.To == group+"cache"
				}
			}
			return db && connected == cache && (v.Nodes[group+"cache"].GetStatus() == "running") == cache
		}
	}
	switch phase {
	case "first", "rootless", "sidecar":
		if r := query("traces", "", 0); len(r.Traces) != 0 || r.Sources.Telemetry != "none-seen" || !noHelpers() {
			t.Fatal("collected before first open")
		}
		view("stand-in, trace and socket edges", func(v *appview.View) bool {
			var traced, connected bool
			for _, edge := range v.Edges {
				if edge.From != api {
					continue
				}
				if edge.To == group+"db" && edge.Source == "traces" {
					traced = edge.GetRps() > 0 && edge.GetP50() == 12 && edge.GetP95() == 12 && edge.Errors != nil
				}
				if edge.To == group+"cache" && edge.Source == "sockets" {
					connected = edge.Rps == nil && edge.Errors == nil && edge.P50 == nil && edge.P95 == nil
				}
			}
			return standIn(v) && traced && connected
		})
		if phase != "sidecar" { // 748 already covers background capture in a pod.
			time.Sleep(6 * time.Second) // past the last-viewer linger
			fresh("collecting with the panel closed")
		}
		if phase != "first" {
			var cache *fleetgrpc.AppNode
			view("private service", func(v *appview.View) bool {
				cache = v.Nodes[group+"cache"]
				return v.Sources.Engine == "own" && cache.GetStatus() == "running"
			})
			if phase == "rootless" && engine == "docker" && cache.GetShell().GetDockerSocket() != "runtime" {
				t.Fatal("the terminal would try the default socket instead of the rootless engine")
			}
			checkApplicationForward(t, ctx, client, fleet, instance, cache, 8080)
			// A stale DNS alias survives the container and prevents the next
			// stand-in from ever claiming the name.
			set(false)
			wait("stand-in removed", noCapture)
			set(true)
			view("stand-in returns after switching off", standIn)
			var cached string
			if engine == "podman" {
				cached = docker("exec", project+"-api", "/fixture", "resolve")
			}
			docker("run", "-d", "--network", project, "--network-alias", "receiver", "--name", project+"-receiver",
				"--label", "com.docker.compose.project="+project, "--label", "com.docker.compose.service=receiver",
				project+":test", "/fixture", "collector")
			view("with real collector", func(v *appview.View) bool {
				return v.Nodes[group+"receiver"].GetStatus() == "running" && v.Sources.StandIn == ""
			})
			fresh("passive capture")
			wait("collector receiving", func() bool {
				return strings.Contains(docker("logs", project+"-receiver"), "received /v1/traces")
			})
			if engine == "podman" {
				// A replacement relay must rejoin at the cached address without
				// taking the name back from the real collector.
				current := docker("exec", project+"-api", "/fixture", "resolve")
				relay := strings.Fields(docker("ps", "-q", "--filter", "label=io.fleet.application.tap", "--filter", "name=fleet-app-receive-"))
				if current == cached || len(relay) != 1 {
					t.Fatalf("expected a relay for %q and a separate collector, got %v and %q", cached, relay, current)
				}
				docker("kill", relay[0])
				wait("replacement delivers cached requests to the collector", func() bool {
					_, err := runEngine("exec", project+"-api", "/fixture", "cached", cached)
					return err == nil
				})
				if docker("exec", project+"-api", "/fixture", "resolve") != current {
					t.Fatal("replacement changed the collector address")
				}
			}
			set(false)
			wait("off removes capture", noCapture)
		}
	case "resumed":
		id := fresh("resumed after fleetd restart without a viewer")
		set(false)
		since := time.Now().UnixMilli()
		wait("off removes capture and the stand-in", noCapture)
		time.Sleep(5 * time.Second) // the discovery watch has idled out
		if r := query("traces", id, 0); len(r.Traces) != 1 || r.Sources.Telemetry != "off" || !r.Sources.GetHasTraces() || len(query("logs", id, 0).Lines) != 2 {
			t.Fatal("lost history after turning off")
		}
		view("off still shows open sockets", offSockets(true))
		compose("stop", "-t", "0", "cache")
		view("off removes closed socket lines", offSockets(false))
		compose("start", "cache")
		view("off sees new socket lines", offSockets(true))
		if len(query("traces", "", since).Traces) != 0 || len(query("logs", "", since).Lines) != 0 || !noCapture() {
			t.Fatal("collected while off")
		}
	case "off":
		view("off remembered after restart", offSockets(true))
		if r := query("traces", "", 0); !noCapture() || len(r.Traces) != 0 || r.Sources.GetHasTraces() {
			t.Fatal("started capture or persisted history while off")
		}
		set(true)
		view("on again", standIn)
		compose("restart", "-t", "1")
		fresh("resumed after compose restart")
		compose("down", "-t", "0")
		if remain := docker("network", "ls", "--filter", "name="+project+"_default", "-q"); remain != "" {
			t.Fatal("helper held the Compose network")
		}
		compose("up", "-d", "api", "db", "cache")
		fresh("up again with a new network")
		// Prevent Docker reusing the address from hiding a broken handover.
		old := compose("exec", "-T", "api", "/fixture", "resolve")
		compose("up", "-d", "receiver")
		view("with real collector", func(v *appview.View) bool {
			return v.Nodes[group+"receiver"].GetStatus() == "running" && v.Sources.StandIn == ""
		})
		fresh("copy from the new collector")
		wait("collector still receiving traces and logs", func() bool {
			out := compose("logs", "receiver")
			return strings.Contains(out, "received /v1/traces") && strings.Contains(out, "received /v1/logs")
		})
		if current := compose("exec", "-T", "api", "/fixture", "resolve"); old == current || current != "10.199.253.222" {
			t.Fatalf("unexpected handover from %q to %q", old, current)
		}
		compose("exec", "-T", "api", "/fixture", "cached", old)
		if src := query("traces", "", 0).Sources; src.TelemetryDetail == appview.InterruptedHandover {
			t.Fatal("warned during a successful handover")
		}
		set(false)
		wait("passive tap removed", noCapture)
		compose("down", "-t", "1")
	default:
		t.Fatal("unknown phase")
	}
}
