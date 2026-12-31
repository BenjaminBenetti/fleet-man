package appview

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

const shop = `
x-svc: &defaults
  image: example/api
  environment: { PASSWORD: never-display }
services:
  app:
    <<: *defaults
    command: ["/app", "--secret", "also-private"]
    depends_on:
      db: {condition: service_healthy}
      migrate: {condition: service_completed_successfully}
    deploy: {replicas: 2}
  db:
    image: postgres:16
    ports: ["127.0.0.1:15432:5432", {target: 3000, published: 3001}]
    expose: [8888/tcp]
  migrate:
    image: alpine
    depends_on: [db]
  admin:
    profiles: [tools]
    image: adminer
`

func writeCompose(t *testing.T, dir, contents string) string {
	t.Helper()
	path := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func serviceContainer(file, name string, at time.Time) container {
	return container{
		Project: "shop", Service: name, Files: []string{file}, Dir: filepath.Dir(file),
		ID: "id-" + name, Number: "1", Started: at,
		Node: &fleetgrpc.AppNode{Name: "temporary_" + name, Kind: "service", Status: "running"},
	}
}

func named(t *testing.T, view part, name string) *fleetgrpc.AppNode {
	t.Helper()
	for _, n := range view.Nodes {
		if n.Name == name {
			return n
		}
	}
	t.Fatalf("missing %q from %v", name, view.Nodes)
	return nil
}

func TestComposeLife(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	cfg := Config{Workspace: dir}
	file := writeCompose(t, dir, shop)
	e := engineUpdate{ID: "docker", Engine: "own"}
	var h History
	if got := h.dockerPart(cfg, e, true, now); len(got.Nodes) != 0 {
		t.Fatal("files alone do not imply a project has run")
	}
	files := findCompose(t.Context(), dir, true)
	if len(files) != 1 || files[0].Path != "compose.yaml" || !files[0].CanStart || !slices.Equal(files[0].Services, []string{"admin", "app", "db", "migrate"}) {
		t.Fatal(files)
	}
	api, migration := serviceContainer(file, "app", now), serviceContainer(file, "migrate", now)
	api.Node.Status, api.Node.ExitCode = "failing", proto.Int32(3)
	api.Node.Product, api.Node.Kind = "nginx", "web"
	migration.Node.Status, migration.Node.ExitCode = "stopped", proto.Int32(0)
	e.Containers = []container{api, migration}
	got := h.dockerPart(cfg, e, true, now)
	if len(got.Nodes) != 4 || len(got.Edges) != 3 || len(got.Groups) != 1 || got.Groups[0].CanForget {
		t.Fatalf("project: %+v", got)
	}
	for _, edge := range got.Edges {
		if edge.Source != "declared" {
			t.Fatal(edge)
		}
	}
	if n := named(t, got, "migrate"); n.Status != "completed" || n.Kind != "job" {
		t.Fatal(n)
	}
	if n := named(t, got, "admin"); n.Status != "absent" || !strings.Contains(n.Reason, "tools") {
		t.Fatal(n)
	}
	if n := named(t, got, "db"); n.Product != "postgresql" || !slices.Equal(n.Ports, []uint32{3000, 5432, 8888}) || len(n.Published) > 0 {
		t.Fatal(n)
	}
	id := named(t, got, "app").Id
	if n := named(t, got, "app"); n.Status != "failing" || n.GetExitCode() != 3 || n.Replicas.GetWant() != 2 {
		t.Fatal(n)
	}

	// The daemon can come back with nothing but the on-disk history.
	data, err := json.Marshal(h)
	if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), "never-display") {
		t.Fatal("history must only contain the selected fields")
	}
	h = History{}
	if err := json.Unmarshal(data, &h); err != nil {
		t.Fatal(err)
	}
	e.Containers = nil
	got = h.dockerPart(cfg, e, true, now.Add(time.Minute))
	if n := named(t, got, "app"); n.Id != id || n.Status != "stopped" || n.Product != "nginx" || !slices.Equal(n.Actions, []string{"start"}) || !got.Groups[0].CanForget {
		t.Fatal(n)
	}
	if n := named(t, got, "db"); n.Status != "absent" {
		t.Fatal(n)
	}
	for _, edit := range []string{"services: [unfinished", "", "# writing", "services:"} {
		writeCompose(t, dir, edit)
		if n := named(t, h.dockerPart(cfg, e, true, now), "app"); n.Status != "stopped" {
			t.Fatal(n)
		}
	}
	writeCompose(t, dir, "services: {app: {}, replacement: {image: redis}}")
	got = h.dockerPart(cfg, e, true, now)
	if len(got.Nodes) != 2 || len(got.Edges) != 0 || named(t, got, "replacement").Status != "absent" {
		t.Fatal(got.Nodes)
	}
	api.ID, api.Node.Status = "recreated", "running"
	e.Containers = []container{api}
	got = h.dockerPart(cfg, e, true, now)
	if n := named(t, got, "app"); n.Id != id || n.Status != "running" {
		t.Fatal(n)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := h.dockerPart(cfg, e, true, now); len(got.Nodes) != 1 || len(h.Projects) != 0 {
		t.Fatal("a live container must survive loss of its file", got.Nodes)
	}
	e.Containers = nil
	if got := h.dockerPart(cfg, e, true, now); len(got.Nodes) != 0 {
		t.Fatal(got.Nodes)
	}
}

func TestComposeEmptyMappingIsAValidEdit(t *testing.T) {
	for _, edit := range []string{"services: {}", "networks: {default: {}}"} {
		if err := parseCompose([]byte(edit), make(map[string]declaration)); err != nil {
			t.Errorf("valid file %q: %v", edit, err)
		}
	}
}

func TestOnlyRememberRegularComposeServices(t *testing.T) {
	now := time.Now()
	c := serviceContainer(writeCompose(t, t.TempDir(), shop), "app", now)
	for name, set := range map[string]func(*container){
		"run":         func(c *container) { c.OneOff = true },
		"auto-remove": func(c *container) { c.AutoRemove = true },
		"no project":  func(c *container) { c.Project = "" },
		"no service":  func(c *container) { c.Service = "" },
		"stdin":       func(c *container) { c.Files = []string{"-"} },
	} {
		t.Run(name, func(t *testing.T) {
			clone := c
			set(&clone)
			var h History
			e := engineUpdate{Engine: "own", ID: "id", Containers: []container{clone}}
			if got := h.dockerPart(Config{}, e, false, now); len(got.Nodes) != 1 {
				t.Fatal(got.Nodes)
			}
			e.Containers = nil
			if got := h.dockerPart(Config{}, e, false, now); len(got.Nodes)+len(h.Projects) != 0 {
				t.Fatal("one-off remembered", got.Nodes)
			}
		})
	}
}

func TestRememberLatestProjectPerFileSet(t *testing.T) {
	now := time.Now()
	file := writeCompose(t, t.TempDir(), shop)
	var h History
	a, b := serviceContainer(file, "app", now), serviceContainer(file, "db", now.Add(time.Second))
	b.Project = "other"
	e := engineUpdate{ID: "id", Engine: "own", Containers: []container{b, a}}
	if got := h.dockerPart(Config{}, e, false, now); len(got.Groups) != 2 || len(h.Projects) != 1 || h.Projects[0].Name != "other" {
		t.Fatal(got.Groups)
	}
	e.Containers = nil
	if got := h.dockerPart(Config{}, e, false, now); len(got.Groups) != 1 || got.Groups[0].Name != "other" {
		t.Fatal(got.Groups)
	}
	if !h.forget("compose/other") || h.forget("compose/other") || len(h.Projects) != 0 {
		t.Fatal("forget did not remove the project")
	}
	e.Containers = []container{a}
	h.dockerPart(Config{}, e, false, now)
	e.Containers = nil
	if got := h.dockerPart(Config{}, e, false, now.Add(projectLife+time.Second)); len(got.Nodes) != 0 || len(h.Projects) != 0 {
		t.Fatal("old project retained")
	}
	e.Containers = []container{a}
	h.dockerPart(Config{}, e, false, now)
	e.ID, e.Containers = "new", nil
	if got := h.dockerPart(Config{}, e, false, now); len(got.Nodes) != 0 {
		t.Fatal("project followed engine switch")
	}
}

func TestComposeProjectCap(t *testing.T) {
	var h History
	now := time.Now()
	e := engineUpdate{Engine: "own", ID: "id"}
	for i := 0; i < 12; i++ {
		c := serviceContainer(writeCompose(t, t.TempDir(), "services: {app: {}}"), "app", now.Add(time.Duration(i)*time.Second))
		c.Project = fmt.Sprint("shop", i)
		e.Containers = append(e.Containers, c)
	}
	if got := h.dockerPart(Config{}, e, false, now); len(got.Nodes) != 12 || len(h.Projects) != 10 {
		t.Fatal("the cap applies only to memory")
	}
	e.Containers = nil
	if got := h.dockerPart(Config{}, e, false, now); len(got.Nodes) != 10 || h.Projects[9].Name != "shop2" {
		t.Fatal(got.Groups)
	}
}

func TestHostSiblingsConfineComposeFiles(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	file := writeCompose(t, dir, shop)
	cfg := Config{Workspace: dir, Host: true}
	c := serviceContainer(file, "db", now)
	c.Files = append(c.Files, filepath.Join(dir, "missing-override.yaml"))
	e := engineUpdate{ID: "id", Engine: "shared", SelfProject: "shop", SelfService: "app", Containers: []container{c}}
	var h History
	got := h.dockerPart(cfg, e, false, now)
	if len(got.Nodes) != 3 || len(h.Projects) != 1 {
		t.Fatal(got.Nodes)
	}
	for _, n := range got.Nodes {
		if n.Name == "app" || len(n.Actions) != 0 {
			t.Fatal(n)
		}
	}
	other := writeCompose(t, t.TempDir(), "services: {hidden: {}}")
	link := filepath.Join(dir, "linked.yaml")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{other, link, "../compose.yaml"} {
		e.Containers[0].Files = []string{path}
		got = h.dockerPart(cfg, e, false, now)
		if len(got.Nodes) != 1 || len(h.Projects) != 0 {
			t.Fatalf("followed %q", path)
		}
	}
}

func TestReplicaRecreateAndActions(t *testing.T) {
	var calls atomic.Int32
	now := time.Now()
	a := serviceContainer("", "job", now)
	a.Node.Actions = []string{"stop", "logs"}
	a.Node.Cpu, a.Node.Memory = proto.Float64(10), proto.Uint64(100)
	a.Target.Action = func(context.Context, string) error { calls.Add(1); return nil }
	a.Target.Logs = func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
		emit(&fleetgrpc.AppLogLine{Text: "ok"})
		return nil
	}
	before, b := a, a
	b.Number, b.ID = "2", "second"
	before.ID = "old"
	n, target := replicas([]container{a, b, before}, 2)
	if n.Replicas.GetReady() != 2 || n.GetCpu() != 20 || n.GetMemory() != 200 || strings.Contains(target.Key, "old") {
		t.Fatal(n, target.Key)
	}
	if err := target.Action(t.Context(), "stop"); err != nil || calls.Load() != 2 {
		t.Fatal(err)
	}
	var lines atomic.Int32
	if err := target.Logs(t.Context(), 100, false, func(*fleetgrpc.AppLogLine) { lines.Add(1) }); err != nil || lines.Load() != 2 {
		t.Fatal(err)
	}
}

func TestComposeExpiryStartsAtLastRunEnd(t *testing.T) {
	now := time.Now()
	c := serviceContainer(writeCompose(t, t.TempDir(), shop), "app", now.Add(-2*projectLife))
	c.Node.Status, c.Node.ExitCode, c.Node.Since = "stopped", proto.Int32(0), proto.Int64(now.Add(-time.Hour).UnixMilli())
	e := engineUpdate{Engine: "own", ID: "id", Containers: []container{c}}
	var h History
	h.dockerPart(Config{}, e, false, now)
	e.Containers = nil
	if got := h.dockerPart(Config{}, e, false, now); named(t, got, "app").Status != "stopped" {
		t.Fatal("lost a recently stopped project")
	}
	if got := h.dockerPart(Config{}, e, false, now.Add(projectLife)); len(got.Groups) != 0 {
		t.Fatal("reading the map extended the lifetime")
	}
}

func TestSharedDevcontainerReadsSiblingDeclarations(t *testing.T) {
	inside := t.TempDir()
	file := writeCompose(t, inside, "services: {workspace: {}, db: {image: postgres}, tools: {profiles: [extra]}}")
	self := dockerInspect{}
	self.Mounts = []dockerMount{{Type: "bind", Source: "/host/checkout", Destination: inside}}
	self.Config.Labels = map[string]string{dockerComposeLabel + "project": "dev", dockerComposeLabel + "service": "workspace"}
	scope := dockerScope{workspace: inside}
	scope.setSelf(&self)
	if got := scope.workspacePath("/host/checkout2/private.yml"); got != "/host/checkout2/private.yml" {
		t.Fatal("translated an unrelated checkout")
	}
	i := dockerInspect{}
	i.Config.Image = "postgres"
	i.Path = "postgres"
	i.State.Status = "running"
	i.State.StartedAt = time.Now()
	i.Config.Labels = map[string]string{
		dockerComposeLabel + "project": "dev", dockerComposeLabel + "service": "db",
		dockerComposeLabel + "project.working_dir": "/host/checkout", dockerComposeLabel + "project.config_files": "/host/checkout/compose.yaml",
	}
	c := newDockerAPI("").describe(t.Context(), &i, scope, container{}, exitUnobserved)
	if c.Dir != inside || !slices.Equal(c.Files, []string{file}) {
		t.Fatalf("unmapped paths %q, %v", c.Dir, c.Files)
	}
	e := engineUpdate{Engine: "shared", ID: "docker", SelfProject: "dev", SelfService: "workspace", Containers: []container{c}}
	var history History
	got := history.dockerPart(Config{Workspace: inside}, e, true, time.Now())
	if len(got.Nodes) != 2 || named(t, got, "tools").Status != "absent" || len(named(t, got, "tools").Actions) != 0 {
		t.Fatalf("unexpected siblings %v", got.Nodes)
	}
	e.Containers = nil
	if n := named(t, history.dockerPart(Config{Workspace: inside}, e, true, time.Now()), "db"); n.Status != "stopped" {
		t.Fatal(n)
	}
}

func TestComposeProxyNeedsProjectDependency(t *testing.T) {
	now := time.Now()
	const project = `
services:
  api: {}
  edge: {image: nginx, depends_on: [api]}
  site: {image: httpd, depends_on: {api: {condition: service_started}}}
  front: {image: caddy, depends_on: [api]}
  gateway: {image: nginx}
  data: {image: redis, depends_on: [api]}
`
	file := writeCompose(t, t.TempDir(), project)
	c := serviceContainer(file, "front", now)
	c.Node.Kind, c.Node.Product, c.Depends = "web", "caddy", "api:service_started:false"
	standalone := serviceContainer(file, "gateway", now)
	standalone.Node.Kind, standalone.Node.Product = "web", "nginx"
	standalone.Depends = "missing:service_started:false,gateway:service_started:false"
	e := engineUpdate{ID: "docker", Engine: "own", Containers: []container{c, standalone}}
	var h History
	view := h.dockerPart(Config{}, e, true, now)
	for name, product := range map[string]string{"edge": "nginx", "site": "httpd", "front": "caddy"} {
		if n := named(t, view, name); n.Kind != "proxy" || n.Product != product {
			t.Errorf("expected %s proxy, got %v", product, n)
		}
	}
	if n := named(t, view, "gateway"); n.Kind != "web" {
		t.Error(n)
	}
	if n := named(t, view, "data"); n.Kind != "cache" {
		t.Error(n)
	}
	e.Containers = nil
	writeCompose(t, filepath.Dir(file), strings.Replace(project, "caddy, depends_on: [api]", "caddy", 1))
	view = h.dockerPart(Config{}, e, true, now)
	if n := named(t, view, "front"); n.Kind != "web" || n.Status != "stopped" {
		t.Errorf("kept an obsolete dependency from the old container: %v", n)
	}
	if n := named(t, view, "edge"); n.Kind != "proxy" {
		t.Error(n)
	}
}

func TestComposeProxyFromWebProgramInCustomImage(t *testing.T) {
	now := time.Now()
	file := writeCompose(t, t.TempDir(), "services: {api: {}, site: {image: custom, depends_on: [api]}, gateway: {image: custom}}")
	for _, program := range []string{"nginx", "httpd", "caddy", "node"} {
		r := identify(Facts{Image: "custom", Argv: []string{program}})
		site, standalone := serviceContainer(file, "site", now), serviceContainer(file, "gateway", now)
		for _, n := range []*fleetgrpc.AppNode{site.Node, standalone.Node} {
			n.Kind, n.Runtime = r.Kind, r.Runtime
		}
		var h History
		e := engineUpdate{Engine: "own", Containers: []container{site, standalone}}
		view := h.dockerPart(Config{}, e, false, now)
		want := "proxy"
		if program == "node" {
			want = "service"
		}
		if n := named(t, view, "site"); n.Kind != want || n.Runtime != r.Runtime {
			t.Errorf("custom %s site: %v", program, n)
		}
		if n := named(t, view, "gateway"); n.Kind != "service" {
			t.Errorf("standalone %s site: %v", program, n)
		}
	}
}

func TestComposeRemembersStoppedWorker(t *testing.T) {
	now := time.Now()
	file := writeCompose(t, t.TempDir(), "services: {consumer: {image: build}, worker: {image: build}}")
	c := serviceContainer(file, "consumer", now.Add(-time.Minute))
	c.Node.Kind = "worker"
	e := engineUpdate{ID: "docker", Engine: "own", Containers: []container{c}}
	var h History
	h.dockerPart(Config{}, e, true, now)
	// A new helper sees no live PID for the same run.
	c.Node.Kind, c.Node.Status = "service", "stopped"
	view := h.dockerPart(Config{}, e, true, now)
	if n := named(t, view, "consumer"); n.Kind != "worker" {
		t.Errorf("lost worker on helper restart: %v", n)
	}
	if n := named(t, view, "worker"); n.Kind != "service" {
		t.Errorf("guessed from a declaration: %v", n)
	}
	e.Containers = nil
	if n := named(t, h.dockerPart(Config{}, e, true, now), "consumer"); n.Kind != "worker" {
		t.Errorf("lost worker on down: %v", n)
	}
	c.Started = now.Add(time.Hour)
	e.Containers = []container{c}
	if n := named(t, h.dockerPart(Config{}, e, true, c.Started), "consumer"); n.Kind != "service" {
		t.Errorf("reused a previous run: %v", n)
	}
}

func TestWorkerRequiresAllReplicasToBePortless(t *testing.T) {
	a := serviceContainer("", "app", time.Now())
	b := serviceContainer("", "app", a.Started)
	a.Node.Kind, b.Number = "worker", "2"
	if n, _ := replicas([]container{a, b}, 2); n.Kind != "service" {
		t.Fatalf("one replica is listening or unknown: %v", n)
	}
	b.Node.Kind = "worker"
	if n, _ := replicas([]container{a, b}, 2); n.Kind != "worker" {
		t.Fatal(n)
	}
}

func TestComposeScaleAndReplicaHealth(t *testing.T) {
	services := make(map[string]declaration)
	if err := parseCompose([]byte("services: {app: {scale: 2}}"), services); err != nil {
		t.Fatal(err)
	}
	if n := services["app"].Replicas; n != 2 {
		t.Errorf("scale: got %d, want 2", n)
	}

	// A CLI scale override leaves the file unchanged. It is the only
	// record of the configured count, but not evidence of a failed replica.
	a := serviceContainer("", "app", time.Now())
	if n, _ := replicas([]container{a}, 2); n.Status != "running" || n.Replicas.GetReady() != 1 || n.Replicas.GetWant() != 2 {
		t.Errorf("healthy after scale down: %v", n)
	}
	b := serviceContainer("", "app", a.Started)
	b.Number, b.Node.Status = "2", "stopped"
	a.Node.Since, b.Node.Since = proto.Int64(10), proto.Int64(20)
	if n, _ := replicas([]container{a, b}, 2); n.Status != "unhealthy" || n.Replicas.GetReady() != 1 || n.GetSince() != 20 {
		t.Errorf("one replica is stopped: %v", n)
	}
	b.Node.Status = "running"
	if n, _ := replicas([]container{a, b}, 1); n.Status != "running" || n.Replicas.GetReady() != 2 || n.Replicas.GetWant() != 2 {
		t.Errorf("healthy after scale up: %v", n)
	}
}

func TestComposeEditsReplaceDependencies(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	file := writeCompose(t, dir, "services: {site: {depends_on: [cache]}, db: {}, cache: {}}")
	site := serviceContainer(file, "site", now)
	site.Node.Kind, site.Node.Product = "web", "nginx"
	site.Depends = "db:service_completed_successfully:false"
	e := engineUpdate{ID: "id", Engine: "own", Containers: []container{site}}
	var h History
	v := h.dockerPart(Config{}, e, true, now)
	if len(v.Edges) != 1 || v.Edges[0].To != "compose/shop/cache" || named(t, v, "db").Kind == "job" {
		t.Errorf("stale dependencies after edit: %v, %v", v.Edges, v.Nodes)
	}
	writeCompose(t, dir, "services: {site: {}, db: {}, cache: {}}")
	v = h.dockerPart(Config{}, e, true, now)
	if len(v.Edges) != 0 || named(t, v, "site").Kind != "web" {
		t.Errorf("removed dependency survived: %v", v.Edges)
	}
	// Labels are still useful with no readable declarations.
	e.Containers = append(e.Containers, serviceContainer(file, "db", now))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	v = h.dockerPart(Config{}, e, true, now)
	if len(v.Edges) != 1 || named(t, v, "site").Kind != "proxy" || named(t, v, "db").Kind != "job" {
		t.Errorf("lost label-only dependencies: %v, %v", v.Edges, v.Nodes)
	}
}

func TestComposeEditsReidentifyRemovedServices(t *testing.T) {
	for _, editWhileRunning := range []bool{false, true} {
		dir, now := t.TempDir(), time.Now()
		file := writeCompose(t, dir, "services: {store: {image: redis}}")
		c := serviceContainer(file, "store", now)
		c.Node.Image, c.Node.Kind, c.Node.Product = "redis", "cache", "redis"
		e := engineUpdate{ID: "docker", Engine: "own", Containers: []container{c}}
		var h History
		h.dockerPart(Config{}, e, true, now)
		if !editWhileRunning {
			e.Containers = nil
			h.dockerPart(Config{}, e, true, now)
		}
		writeCompose(t, dir, "services: {store: {image: postgres:16}}")
		if editWhileRunning {
			if n := named(t, h.dockerPart(Config{}, e, true, now), "store"); n.Image != "redis" || n.Product != "redis" {
				t.Fatalf("declaration changed a live product: %v", n)
			}
		}
		e.Containers = nil
		n := named(t, h.dockerPart(Config{}, e, true, now), "store")
		if n.Status != "stopped" || n.Image != "postgres:16" || n.Kind != "database" || n.Product != "postgresql" {
			t.Errorf("edit while running %v: %v", editWhileRunning, n)
		}
	}
}

func TestComposeDeclaredPortRanges(t *testing.T) {
	services := make(map[string]declaration)
	if err := parseCompose([]byte(`
services:
  app:
    ports: ["127.0.0.1:4000-4003:80-83", {target: 81, published: 8081}]
    expose: ["9000-9002/udp", "65535-65536", "100-90", "0-1"]
  many: {expose: ["1-65535", "1-65535"]}
`), services); err != nil {
		t.Fatal(err)
	}
	if got := services["app"].Ports; !slices.Equal(got, []uint32{80, 81, 82, 83, 9000, 9001, 9002}) {
		t.Errorf("declared target ports: %v", got)
	}
	if got := len(services["many"].Ports); got != maxNodePorts {
		t.Errorf("unbounded range: %d ports", got)
	}
}

func TestComposeSinceWhenMissing(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	api := serviceContainer(writeCompose(t, dir, shop), "app", now)
	e := engineUpdate{ID: "docker", Engine: "own", Containers: []container{api}}
	var h History
	at := func(d time.Duration, name string) int64 {
		return named(t, h.dockerPart(Config{Workspace: dir}, e, true, now.Add(d)), name).GetSince()
	}
	if at(0, "admin") != now.UnixMilli() || at(time.Hour, "admin") != now.UnixMilli() {
		t.Fatal("never-started profile lost its first observation")
	}
	e.Containers = nil
	if at(time.Hour, "app") != now.Add(time.Hour).UnixMilli() || at(2*time.Hour, "app") != now.Add(time.Hour).UnixMilli() {
		t.Fatal("removed service lost its stop time")
	}
}

func TestComposeGroupLocation(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	dir := filepath.Join(root, "token=shop")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for _, tc := range []struct{ dir, where string }{
		{dir, "token=shop/compose.yaml"},
		{outside, filepath.ToSlash(filepath.Join(outside, "compose.yaml"))},
	} {
		var h History
		cfg := Config{Workspace: root}
		c := serviceContainer(writeCompose(t, tc.dir, shop), "app", now)
		e := engineUpdate{ID: "docker", Engine: "own", Containers: []container{c}}
		for range 2 {
			got := h.dockerPart(cfg, e, true, now)
			if len(got.Groups) != 1 || got.Groups[0].Where != tc.where {
				t.Errorf("groups %v, want location %q", got.Groups, tc.where)
			}
			e.Containers = nil
		}
	}
	if files := findCompose(t.Context(), root, true); len(files) != 1 || files[0].Path != filepath.Join("token=shop", "compose.yaml") {
		t.Fatalf("workspace files: %v", files)
	}
}
