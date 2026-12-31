package appview

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestExporterSettings(t *testing.T) {
	var d dockerInspect
	d.Config.Env = []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://otel:5317",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=https://example.test/v1/logs?token=secret",
		"OTEL_EXPORTER_OTLP_HEADERS=api_key=secret",
		"OTEL_TRACES_SAMPLER=parentbased_traceidratio", "OTEL_TRACES_SAMPLER_ARG=0.2",
	}
	want := exporterConfig{[]endpoint{
		{host: "otel", port: 5317, alias: true, target: "http://otel:5317"},
		{host: "example.test", port: 443, tls: true, target: "https://example.test/v1/logs?token=secret"},
	}, true}
	if got := exporterSettings(&d); !reflect.DeepEqual(got, want) {
		t.Fatalf("exporters %+v", got)
	}
	d.HostConfig.ExtraHosts = []string{"otel:10.0.0.9"}
	if exporterSettings(&d).endpoints[0].alias {
		t.Fatal("must respect /etc/hosts")
	}
	d.HostConfig.ExtraHosts = nil
	d.HostConfig.DNSSearch = []string{"internal.test"}
	if exporterSettings(&d).endpoints[0].alias {
		t.Fatal("must respect search domains")
	}
	d.HostConfig.DNSSearch = nil
	d.HostConfig.DNS = []string{"192.0.2.1"}
	if exporterSettings(&d).endpoints[0].alias {
		t.Fatal("must respect an explicit DNS server")
	}
	d.Config.Env = append(d.Config.Env, "OTEL_SDK_DISABLED=true")
	if len(exporterSettings(&d).endpoints) != 0 {
		t.Fatal("disabled exporter")
	}
	d.Config.Env = []string{"OTEL_SERVICE_NAME=worker", "OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf"}
	if got := exporterSettings(&d).endpoints; len(got) != 1 || !got[0].local || got[0].port != 4318 || got[0].target != "localhost:4318" {
		t.Fatalf("implicit endpoint %+v", got)
	}
	d.Config.Env = []string{"OTEL_EXPORTER_OTLP_ENDPOINT=http://[::1]:4317", "OTEL_LOGS_EXPORTER=none"}
	if got := exporterSettings(&d).endpoints; len(got) != 1 || !got[0].local || got[0].alias {
		t.Fatalf("loopback %+v", got)
	}
	for _, s := range []string{"http://bad!name:1234", "unix:///tmp/foo", "foo:99999", "https://", "host:0"} {
		if _, ok := parseEndpoint(s, ""); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func socketContainer(id, name, ip string, started time.Time) container {
	return container{
		ID: strings.Repeat(id, 64), Project: "shop", Service: name, Started: started,
		Node:     &fleetgrpc.AppNode{Name: name, Status: "running", Kind: "service"},
		Networks: map[string]dockerNetwork{"shop_default": {NetworkID: strings.Repeat("9", 64), IPAddress: ip, Aliases: []string{name}}},
	}
}

func TestSocketTables(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var tables [2]socketTable
	tables[0].read(strings.NewReader(` 0: 0200000A:BEEF 0300000A:1F40 06 00000000:00000000 03:00001388
 1: 0200000A:BEE1 0300000A:1F40 06 00000000:00000000 01:00001388
 2: 0200000A:BEE2 0300000A:1F40 02 00000000:00000000 01:00001388
 3: 0200000A:BEE3 0400000A:1F40 01 00000000:00000000 00:00000000
`), now)
	tables[1].read(strings.NewReader(" 0: 00000000000000000000000000000000:1F40 00000000:0000 0A - -\n"), now)
	if len(tables[0].rows) != 2 || tables[0].rows[0].closed != now.Add(-10*time.Second) {
		t.Fatalf("rows %+v", tables[0].rows)
	}
	cs := []container{socketContainer("a", "web", "10.0.0.2", now.Add(-time.Hour)), socketContainer("b", "api", "10.0.0.3", now.Add(-time.Hour))}
	owners := ownership(nil).observe(cs, now)
	got := owners.connections(cs, tables[:], nil)
	k := link{"compose/shop/web", "compose/shop/api"}
	if len(got) != 1 || !reflect.DeepEqual(got, map[link]bool{k: false}) {
		t.Fatalf("edges %v", got)
	}
	v := NewView(nil)
	for _, c := range cs {
		v.Nodes[c.nodeID()] = c.Node
	}
	v.Edges["declared"] = &fleetgrpc.AppEdge{Id: "declared", From: k.from, To: k.to, Source: "declared"}
	v.sockets(got)
	if e := v.Edges["declared"]; len(v.Edges) != 1 || e.Source != "sockets" || e.Rps != nil || e.Errors != nil || e.P95 != nil || e.P50 != nil {
		t.Fatalf("declared upgrade %v", e)
	}
	cs[1] = socketContainer("c", "cache", "10.0.0.3", now.Add(-time.Hour))
	owners = owners.observe(cs, now)
	if got := owners.connections(cs, tables[:], nil); len(got) != 0 {
		t.Fatalf("attributed old connection to new owner %v", got)
	}
	tables[0].read(strings.NewReader("0: 0200000A:0001 0300000A:10DD 01 - -"), now)
	if got := owners.connections(cs, tables[:], nil); len(got) != 0 {
		t.Fatalf("no listener %v", got)
	}
	tables[1].read(strings.NewReader("0: 0300000A:10DD 00000000:0000 0A - -"), now)
	if got := owners.connections(cs, tables[:], nil); len(got) != 1 || !got[link{k.from, cs[1].nodeID()}] {
		t.Fatalf("OTLP %v", got)
	}
	if got := owners.connections(cs, tables[:], map[string]bool{cs[0].ID: true}); len(got) != 0 {
		t.Fatalf("ambiguous namespace %v", got)
	}
}

func TestSocketDiscoveryWithoutCapture(t *testing.T) {
	now := time.Now()
	app := socketContainer("a", "web", "10.0.0.2", now)
	app.Exporter = exporterConfig{endpoints: []endpoint{{host: "missing", port: 4317, alias: true}}, sampled: true}
	db := socketContainer("b", "db", "10.0.0.3", now)
	cs := []container{app, db}
	tables := make([]socketTable, len(cs))
	tables[0].read(strings.NewReader("0: 0200000A:BB00 0300000A:1538 01 - -"), now)
	tables[1].read(strings.NewReader("0: 0300000A:1538 00000000:0000 0A - -"), now)
	p, _ := socketPlan(cs, tables, nil, now)
	if _, ok := p.links[link{app.nodeID(), db.nodeID()}]; !ok || len(p.specs)+len(p.routes) != 0 || p.sampled || p.missing {
		t.Fatal("socket-only discovery also planned telemetry or lost a connection", p)
	}
	tables[0] = socketTable{}
	p, _ = socketPlan(cs, tables, p.owners, now.Add(time.Second))
	if len(p.links) != 0 {
		t.Fatal("stale connection", p.links)
	}
}

func TestProcessIdentity(t *testing.T) {
	proc := t.TempDir()
	p := filepath.Join(proc, "1234")
	if err := os.MkdirAll(filepath.Join(p, "net"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	c := socketContainer("a", "app", "10.0.0.2", now)
	c.PID = 1234
	write("net/tcp6", "0: 0000000000000000FFFF00000200000A:10DD 00000000:0000 0A - -")
	write("cgroup", "0::/docker/"+strings.Repeat("b", 64)+"\n")
	if got := readTables(proc, []container{c}, now); len(got[0].listeners) != 0 {
		t.Fatal("used unrelated PID")
	}
	write("cgroup", fmt.Sprintf("0::/system.slice/docker-%s.scope\n", c.ID))
	if got := readTables(proc, []container{c}, now); !got[0].listens(netip.MustParseAddrPort("10.0.0.2:4317")) {
		t.Fatal("missing mapped IPv4 listener")
	}
	// Without systemd, rootless engines leave the process in the root
	// cgroup. The engine's hostname mount still carries the full ID.
	write("cgroup", "0::/\n")
	for path, visible := range map[string]bool{
		"/data/containers/" + c.ID + "/hostname":                            true,
		"/run/containers/overlay-containers/" + c.ID + "/userdata/hostname": true,
		"/data/containers/" + c.ID[:12] + "/hostname":                       false,
		"/data/containers/" + strings.Repeat("c", 64) + "/hostname":         false,
	} {
		write("mountinfo", "1 2 3 "+path+" /etc/hostname rw - x fs rw\n")
		got := readTables(proc, []container{c}, now)
		if (len(got[0].listeners) != 0) != visible {
			t.Errorf("wrong process identity for %s", path)
		}
	}
}
