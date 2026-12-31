package appview

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

func TestCapturePlan(t *testing.T) {
	now := time.Now()
	a := socketContainer("a", "api", "10.0.0.2", now)
	b := socketContainer("b", "worker", "10.0.0.3", now)
	a.Exporter = exporterConfig{[]endpoint{{host: "collector", port: 4317, alias: true}}, true}
	b.Exporter = exporterConfig{[]endpoint{{host: "collector", port: 5318, alias: true}}, false}
	n := a.Networks["shop_default"].NetworkID
	key := "alias/" + n + "/collector"
	drivers := map[string]string{n: "bridge"}
	plan := func(cs ...container) capturePlan {
		return captureFor(cs, make([]socketTable, len(cs)), drivers, nil, now)
	}
	p := plan(a, b)
	if len(p.specs) != 2 || !p.sampled || len(p.routes) != 2 || !slices.Equal(p.specs["host"].scope.Ports, []uint16{4317, 4318, 5318}) {
		t.Fatalf("unexpected scope %+v", p)
	}
	scope := p.specs["host"].scope
	if !scope.Host || scope.Sender(netip.MustParseAddr("10.0.0.2"), 5318) != "" || scope.Sender(netip.MustParseAddr("10.0.0.3"), 5318) != b.nodeID() {
		t.Fatal("accepted another application's custom port")
	}
	if r := p.specs[key]; r.alias != "collector" || !r.members[a.ID] || !r.members[b.ID] || !slices.Equal(r.scope.Ports, []uint16{4317, 5318}) {
		t.Fatalf("missing joint alias %+v", r)
	}
	x := socketContainer("c", "collector", "10.0.0.4", now)
	x.Node.Kind = "collector"
	p = plan(a, b, x)
	if len(p.specs) != 1 || len(p.specs["host"].scope.Sources) != 2 || p.missing {
		t.Fatalf("re-exporter or conflicting receiver %+v", p)
	}
	x.Node.Status = "stopped"
	p = plan(a, b, x)
	if _, exists := p.specs[key]; exists || !p.missing {
		t.Fatal("took a stopped user's name")
	}
	for _, driver := range []string{"ipvlan", "overlay"} {
		drivers[n] = driver
		p = plan(a, x)
		if s := p.specs[logKey(a)]; len(p.specs) != 1 || s.mode != "container:"+a.ID || s.scope.Sources[netip.MustParseAddr("10.0.0.2")] != a.nodeID() {
			t.Fatalf("blind %s %+v", driver, p)
		}
	}
}

func TestCaptureProbesBeforeExporterDiscovery(t *testing.T) {
	now := time.Now()
	app := socketContainer("a", "api", "10.0.0.2", now)
	cs := []container{app}
	tables := make([]socketTable, len(cs))
	scope := func() tap.Scope {
		return captureFor(cs, tables, nil, nil, now).specs["host"].scope
	}
	idle := scope()
	if !idle.Probing || !slices.Equal(idle.Ports, []uint16{4317, 4318}) || len(idle.Sources) != 1 {
		t.Fatal("default OTLP ports must still be watched", idle)
	}
	cs[0].Exporter.endpoints = []endpoint{{host: "receiver", port: 4318}}
	if configured := scope(); configured.Probing || configured.Equal(idle) {
		t.Fatal("an exporter on a standard port did not update the scope", configured)
	}
	cs[0].Exporter.endpoints = nil
	tables[0].listeners = map[netip.AddrPort]bool{netip.MustParseAddrPort("[::]:4317"): true}
	if scope().Probing {
		t.Fatal("ignored an OTLP listener")
	}
	tables[0].listeners = nil
	collector := socketContainer("c", "receiver", "10.0.0.3", now)
	collector.Node.Kind = "collector"
	cs = append(cs, collector)
	tables = append(tables, socketTable{})
	if scope().Probing {
		t.Fatal("ignored a collector")
	}
}

func TestCollectorListeners(t *testing.T) {
	now := time.Now()
	app := socketContainer("a", "api", "10.0.0.2", now)
	app.Exporter = exporterConfig{endpoints: []endpoint{{host: "collector", port: 4317, alias: true}}}
	old := socketContainer("b", "collector", "10.0.0.3", now)
	old.Node.Kind, old.Node.Status = "collector", "stopped"
	replica := socketContainer("c", "collector", "10.0.0.4", now)
	replica.Node.Kind = "collector"
	cs := []container{app, old, replica}
	drivers := map[string]string{app.Networks["shop_default"].NetworkID: "bridge"}
	for listener, missing := range map[string]bool{
		"": false, "127.0.0.1:4317": true, "10.0.0.4:4318": true,
		"10.0.0.4:4317": false, "[::]:4317": false, "0.0.0.0:4317": false,
	} {
		tables := make([]socketTable, len(cs))
		if listener != "" {
			tables[2].listeners = map[netip.AddrPort]bool{netip.MustParseAddrPort(listener): true}
		}
		p := captureFor(cs, tables, drivers, nil, now)
		if p.missing != missing || len(p.specs) != 1 || p.specs["host"].alias != "" {
			t.Errorf("listener %q produced missing=%t with %d helpers", listener, p.missing, len(p.specs))
		}
	}
}

func TestLocalCapture(t *testing.T) {
	now := time.Now()
	app := socketContainer("a", "app", "10.0.0.2", now)
	app.Exporter = exporterConfig{endpoints: []endpoint{{local: true, host: "localhost", port: 4317}}}
	cs := []container{app}
	p := captureFor(cs, make([]socketTable, 1), nil, nil, now)
	if !p.missing || len(p.specs) != 1 || p.specs[logKey(app)].alias != "" {
		t.Fatal("localhost must remain free")
	}
	collector := socketContainer("c", "collector", "", now)
	collector.Mode = "container:" + app.ID
	collector.Networks = nil
	collector.Node.Kind = "collector"
	cs = append(cs, collector)
	tables := []socketTable{{listeners: map[netip.AddrPort]bool{netip.MustParseAddrPort("[::]:4317"): true}}, {}}
	p = captureFor(cs, tables, nil, nil, now)
	if p.missing || len(p.specs) != 1 || p.specs[logKey(app)].scope.Sources[netip.IPv6Loopback()] != app.nodeID() {
		t.Fatalf("lost shared-namespace sender %+v", p)
	}
	cs[0].Started = now.Add(time.Second)
	p = captureFor(cs, tables, nil, p.owners, now)
	if _, stale := p.specs[logKey(app)]; stale || len(p.specs) != 1 {
		t.Fatalf("did not rejoin on restart %+v", p)
	}
}

func TestCaptureScopeAndStates(t *testing.T) {
	now := time.Now()
	cs := []container{socketContainer("a", "app", "10.0.0.2", now)}
	cs[0].Exporter = exporterConfig{endpoints: []endpoint{{host: "remote.test", port: 443, tls: true}}}
	var wg sync.WaitGroup
	w := newCaptureWatch(t.Context(), &wg)
	w.plan = captureFor(cs, make([]socketTable, 1), nil, nil, now)
	v := NewView(&fleetgrpc.AppSources{})
	w.apply(v, engineUpdate{})
	if v.Sources.Telemetry != "encrypted" || len(w.plan.specs) != 1 || slices.Contains(w.plan.specs["host"].scope.Ports, 443) {
		t.Fatal(v.Sources)
	}
	w.jobs["host"] = &captureJob{spec: w.plan.specs["host"], ready: true, cancel: func() {}}
	r := tap.Record{Node: cs[0].nodeID(), Source: netip.MustParseAddr("10.0.0.2"), Destination: netip.MustParseAddrPort("10.0.0.4:4317")}
	if !w.valid(r) {
		t.Fatal("current sender rejected")
	}
	r.Source = netip.MustParseAddr("10.0.0.3")
	if w.valid(r) {
		t.Fatal("admitted an unrelated sender")
	}
	w.update(true, engineUpdate{Engine: "shared", Containers: cs})
	if len(w.jobs) != 0 || w.plan.detail == "" {
		t.Fatal("unsafe shared engine")
	}
	w.update(false, engineUpdate{})
	if len(w.plan.specs) != 0 || w.plan.detail != "" {
		t.Fatal("retained previous plan while off")
	}
}

func TestSharedEngineIsolation(t *testing.T) {
	// Both projects have a service named api on the workspace bridge.
	// A stale receiver guard must not inspect foreign create events either.
	me, local, other := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	joined := make(chan struct{})
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		const network = `"NetworkSettings":{"Networks":{"shop_default":{"NetworkID":"bridge","IPAddress":"10.0.0.2"}}}`
		const own = `"Labels":{"com.docker.compose.project":"shop","com.docker.compose.project.working_dir":"/shop","com.docker.compose.service":"api"}`
		const foreign = `"Labels":{"com.docker.compose.project":"other","com.docker.compose.project.working_dir":"/other","com.docker.compose.service":"api"}`
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"host"}`)
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,%s,"Config":{%s}}`, me, network, own)
		case "/events":
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-joined:
			}
			fmt.Fprintf(w, "{\"Action\":\"create\",\"ID\":%q}\n", other)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q,%s},{"Id":%q,%s,%s},{"Id":%q,%s,%s}]`, me, network, local, network, own, other, network, foreign)
		case "/containers/" + local + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Path":"api",%s,"State":{"Status":"running","Pid":123,"StartedAt":"2026-01-01T00:00:00Z"},
				"Config":{%s,"Env":["OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4317"]}}`, local, network, own)
		default:
			t.Errorf("unexpected shared-engine request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	defer wg.Wait()
	defer cancel()
	w := newCaptureWatch(ctx, &wg)
	w.guard.current.Store(&[]withdrawal{{spec: tapSpec{network: "shop_default", alias: "collector"}}})
	next := testDockerWatch(t, Config{Socket: socket, ContainerID: me, Workspace: "/shop", guard: &w.guard})
	first := next()
	close(joined)
	for _, engine := range []engineUpdate{first, next()} {
		if engine.Engine != "shared" || len(engine.Containers) != 1 || engine.Containers[0].ID != local || engine.Other != 1 {
			t.Fatalf("wrong shared inventory: %+v", engine)
		}
		c := engine.Containers[0]
		if c.PID != 0 || len(c.Networks) != 0 || len(c.Exporter.endpoints) != 0 {
			t.Fatal("kept a host PID or addresses for telemetry")
		}
		for _, enabled := range []bool{true, false, true} {
			w.update(enabled, engine)
			if w.api != nil || len(w.jobs)+len(w.console.streams)+len(w.plan.owners)+len(w.plan.routes) != 0 ||
				enabled && w.plan.detail != SharedTelemetryDetail {
				t.Fatalf("active observer on shared engine, enabled=%t", enabled)
			}
		}
	}
}

func TestWithdrawImmediately(t *testing.T) {
	id := strings.Repeat("f", 64)
	path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"Id":%q,"Name":"/new","NetworkSettings":{"Networks":{"shop_default":{"Aliases":["otel"]}}}}`, id)
	})
	d := newDockerAPI(path)
	defer d.client.CloseIdleConnections()
	for _, action := range []string{"kill", "create", "disconnect"} {
		ctx, cancel := context.WithCancel(t.Context())
		var g withdrawalGuard
		h := handover{withdraw: make(chan struct{}, 1)}
		g.current.Store(&[]withdrawal{{tapSpec{network: "shop_default", alias: "otel", members: map[string]bool{id: true}}, cancel, h}})
		g.event(t.Context(), d, dockerEvent{Action: action, ID: id})
		if action == "create" {
			if ctx.Err() != nil || len(h.withdraw) != 1 {
				t.Fatal("expected orderly handover")
			}
		} else if ctx.Err() == nil {
			t.Errorf("late stand-in on %s", action)
		}
		cancel()
	}
}

func TestReceiverStatus(t *testing.T) {
	var wg sync.WaitGroup
	w := newCaptureWatch(t.Context(), &wg)
	const address = "http://User:Password@Collector:4317/v1/Traces?key=Test#Part"
	now := time.Now()
	app := socketContainer("a", "app", "10.0.0.2", now)
	var inspect dockerInspect
	inspect.Config.Env = []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + address}
	app.Exporter = exporterSettings(&inspect)
	network := app.Networks["shop_default"].NetworkID
	w.plan = captureFor([]container{app}, make([]socketTable, 1), map[string]string{network: "bridge"}, nil, now)
	key := "alias/" + network + "/collector"
	s := w.plan.specs[key]
	if s.alias != "collector" || !slices.Equal(s.scope.Ports, []uint16{4317}) {
		t.Fatalf("wrong receiver: %+v", s)
	}
	// The engine lists a running helper during the DNS probe and for
	// a short time after its failure, before the next refresh.
	d := engineUpdate{receivers: map[string]bool{s.name(""): true}}
	v := NewView(&fleetgrpc.AppSources{})
	w.jobs[key] = &captureJob{spec: s}
	w.apply(v, d)
	if v.Sources.StandIn != "" || v.Sources.GetWaiting() || v.Sources.GetUnservedTarget() != address {
		t.Fatal("announced an unverified receiver")
	}
	w.jobs[key].ready = true
	w.apply(v, d)
	if !v.Sources.GetWaiting() || v.Sources.StandIn != address || v.Sources.UnservedTarget != nil {
		t.Fatal("missing verified first listen", v.Sources)
	}
	delete(w.jobs, key)
	w.retry[key] = captureRetry{dns: true}
	w.apply(v, d)
	if v.Sources.StandIn != "" || v.Sources.TelemetryDetail == "" || v.Sources.GetWaiting() || v.Sources.UnservedTarget != nil {
		t.Fatal("announced a failed DNS probe")
	}
	delete(w.retry, key)
	w.apply(v, d)
	if v.Sources.StandIn != address {
		t.Fatal("lost another fleet's receiver")
	}
}

func TestUnservedDestination(t *testing.T) {
	now := time.Now()
	app := socketContainer("a", "app", "10.0.0.2", now)
	for addr, missing := range map[string]bool{
		"http://LOCALHOST:5318/path/Secret?key=SECRET#Secret": true,
		"http://[::1]:4317/v1/traces":                         true,
		"http://collector:4317/SECRET":                        true,
		"http://user:Pa%24s@staging:4317":                     true,
		"http://[::1%25SECRET]:4317":                          false,
		"http://ghp_123456789012345678901234:4317":            true,
		"https://remote.example:443/v1/traces?key=SECRET":     false,
	} {
		want := ""
		if missing {
			want = addr
		}
		var d dockerInspect
		d.Config.Env = []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + addr, "OTEL_EXPORTER_OTLP_HEADERS=token=qa-env-marker"}
		app.Exporter = exporterSettings(&d)
		w := newCaptureWatch(t.Context(), new(sync.WaitGroup))
		w.plan = captureFor([]container{app}, make([]socketTable, 1), nil, nil, now)
		v := NewView(&fleetgrpc.AppSources{})
		w.apply(v, engineUpdate{})
		if v.Sources.GetUnservedTarget() != want || (want != "") != (v.Sources.Telemetry == "nothing-listening") ||
			strings.Contains(v.Sources.String(), "qa-env-marker") || v.Sources.GetWaiting() {
			t.Errorf("%q: %v", addr, v.Sources)
		}
	}
}

func TestNoStandInWhileDraining(t *testing.T) {
	var g withdrawalGuard
	receiver := tapSpec{alias: "collector", members: map[string]bool{"api": true}}
	kill := dockerEvent{Action: "kill", ID: "api"}
	kill.Actor.Attributes = map[string]string{"signal": "15"}
	g.event(t.Context(), nil, kill)
	if !g.draining(receiver) || g.draining(tapSpec{members: map[string]bool{"other": true}}) {
		t.Fatal("did not scope a shutdown to its own network")
	}
	g.event(t.Context(), nil, dockerEvent{Action: "start", ID: "api"})
	if g.draining(receiver) {
		t.Fatal("held a restarted app")
	}
	for _, name := range []string{"1", "SIGUSR1", "19", "CONT", "SIGSTOP"} {
		kill.Actor.Attributes["signal"] = name
		g.event(t.Context(), nil, kill)
		if g.draining(receiver) {
			t.Fatalf("treated signal %s as termination", name)
		}
	}
}

func TestHiddenDockerNames(t *testing.T) {
	hidden, finished := strings.Repeat("e", 64), strings.Repeat("f", 64)
	path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprintf(w, `[{"Id":%q,"Labels":{"org.testcontainers":"true"},"State":"exited","NetworkSettings":{"Networks":{"test":{}}}},{"Id":%q,"State":"exited"}]`, hidden, finished)
		case strings.HasSuffix(r.URL.Path, "/containers/"+finished+"/json"):
			fmt.Fprintf(w, `{"Id":%q,"Name":"/Old","State":{"Status":"exited"},"NetworkSettings":{"Networks":{"app":{"Aliases":["OTEL"]}}}}`, finished)
		default:
			t.Errorf("unexpected inspection %s", r.URL.Path)
		}
	})
	v := dockerView{api: newDockerAPI(path)}
	defer v.api.client.CloseIdleConnections()
	for _, dirty := range []map[string]bool{nil, {}} {
		if err := v.refresh(t.Context(), dirty); err != nil {
			t.Fatal(err)
		}
		if len(v.update.Containers) != 0 || v.update.Finished != 1 || !v.update.reserved[networkName{"app", "old"}] {
			t.Fatal(v.update)
		}
		var wg sync.WaitGroup
		w := newCaptureWatch(t.Context(), &wg)
		w.plan.specs = map[string]tapSpec{
			"stopped": {network: "app", alias: "otel"},
			"hidden":  {network: "test", alias: "otel"},
			"missing": {network: "app", alias: "absent"},
		}
		w.reconcile(v.update)
		if len(w.plan.specs) != 1 || w.plan.specs["missing"].alias != "absent" || !w.plan.missing {
			t.Fatal(w.plan)
		}
	}
}
