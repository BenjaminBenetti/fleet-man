package appview

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/devmeta"
)

func TestDockerFailedCheckDetail(t *testing.T) {
	for _, tc := range []struct{ output, reason, cause string }{
		{"\n\x1b[31mGET /healthz returned 503\x1b[0m\npassword=check", "GET /healthz returned 503\npassword=check", "Health check 503"},
		{"  % Total    % Received\n Dload Upload Total\r 0 0 0 0 --:--:--\rcurl: (22) The requested URL returned error: 404", "  % Total    % Received\n Dload Upload Total\n 0 0 0 0 --:--:--\ncurl: (22) The requested URL returned error: 404", "Health check 404"},
		{"\n+ curl -H private\r\nHTTP/1.1 502 Bad Gateway", "+ curl -H private\nHTTP/1.1 502 Bad Gateway", "Health check 502"},
		{"refused after 503 ms token=private", "refused after 503 ms token=private", "Health check failing"},
		{"", "", "Health check failing"},
		{strings.Repeat("界", 4000), strings.Repeat("界", 239) + "…", "Health check failing"},
	} {
		var s dockerState
		encoded, _ := json.Marshal(tc.output)
		err := json.Unmarshal(fmt.Appendf(nil, `{"Status":"running","Health":{"Status":"unhealthy","FailingStreak":451,"Log":[
			{"ExitCode":1,"Output":"older failure"},{"ExitCode":1,"Output":%s}]}}`, encoded), &s)
		if err != nil {
			t.Fatal(err)
		}
		n := new(fleetgrpc.AppNode)
		(&dockerInspect{State: s}).apply(n, exitUnobserved, container{})
		want := "Health check failing"
		if tc.reason != "" {
			want += ": " + tc.reason
		}
		if n.Cause != tc.cause || n.Reason != want+" (451 consecutive failures)" {
			t.Errorf("cause %q, reason %q", n.Cause, n.Reason)
		}
	}
}

func TestDockerStatus(t *testing.T) {
	for _, tc := range []struct {
		state, health string
		exit          int32
		kill, oom     bool
		want          string
	}{
		{"created", "", 0, false, false, "starting"},
		{"running", "", 0, false, false, "running"},
		{"running", "healthy", 0, false, false, "running"},
		{"running", "starting", 0, false, false, "starting"},
		{"running", "unhealthy", 0, false, false, "unhealthy"},
		{"paused", "", 0, false, false, "stopped"},
		{"restarting", "", 1, false, false, "failing"},
		{"exited", "", 3, false, false, "failing"},
		{"exited", "", 3, true, false, "stopped"},
		{"exited", "", 137, true, true, "failing"},
		{"exited", "", 0, false, false, "stopped"},
		{"exited", "", 130, false, false, "stopped"},
		{"exited", "", 137, false, false, "stopped"},
		{"exited", "", 143, false, false, "stopped"},
		{"exited", "", 255, false, false, "stopped"},
	} {
		s := dockerState{Status: tc.state, ExitCode: tc.exit, OOMKilled: tc.oom, StartedAt: time.UnixMilli(20), FinishedAt: time.UnixMilli(40)}
		s.Health.Status = tc.health
		n := new(fleetgrpc.AppNode)
		exit := exitUnobserved
		if tc.kill {
			exit = dockerStopped
		}
		(&dockerInspect{State: s}).apply(n, exit, container{})
		if n.Status != tc.want || tc.oom && n.Cause != "Out of memory" {
			t.Errorf("%+v: got %s (%s)", tc, n.Status, n.Cause)
		}
		if tc.state == "exited" && (n.ExitCode == nil || *n.ExitCode != tc.exit || n.GetSince() != 40) {
			t.Errorf("missing exit information for %+v: %v", tc, n)
		}
		if tc.want == "running" && (n.ExitCode != nil || n.GetSince() != 20) {
			t.Errorf("unexpected running information for %+v: %v", tc, n)
		}
	}
}

func TestDockerLooseContainers(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		change func(i *dockerInspect)
		hidden bool
	}{
		{"short command", func(i *dockerInspect) {}, true},
		{"still running", func(i *dockerInspect) { i.State.Status = "running" }, false},
		{"a minute", func(i *dockerInspect) { i.State.StartedAt = now.Add(-time.Minute) }, false},
		{"failure", func(i *dockerInspect) { i.State.ExitCode = 1 }, false},
		{"old failure", func(i *dockerInspect) { i.State.ExitCode = 1; i.State.FinishedAt = now.Add(-25 * time.Hour) }, true},
		{"published", func(i *dockerInspect) {
			i.HostConfig.PortBindings = map[string][]dockerBinding{"80/tcp": {{HostPort: "8080"}}}
		}, false},
		{"restart", func(i *dockerInspect) { i.HostConfig.RestartPolicy.Name = "always" }, false},
		{"compose service", func(i *dockerInspect) {
			i.Config.Labels = map[string]string{dockerComposeLabel + "project": "shop", dockerComposeLabel + "service": "db"}
		}, false},
		{"one-off", func(i *dockerInspect) {
			i.Config.Labels = map[string]string{dockerComposeLabel + "project": "shop", dockerComposeLabel + "service": "db", dockerComposeLabel + "oneoff": "True"}
		}, true},
	} {
		i := dockerInspect{State: dockerState{Status: "exited", FinishedAt: now, StartedAt: now.Add(-59 * time.Second)}}
		tc.change(&i)
		if i.finished(now) != tc.hidden {
			t.Errorf("%s: want hidden=%t", tc.name, tc.hidden)
		}
	}
}

func TestDockerSharedFilter(t *testing.T) {
	self := dockerInspect{}
	self.ID = "self"
	self.Config.Labels = map[string]string{dockerComposeLabel + "project": "dev", dockerComposeLabel + "project.working_dir": "/checkout"}
	self.Mounts = []dockerMount{{Type: "bind", Source: "/home/projects", Destination: "/workspaces"}}
	self.NetworkSettings.Networks = map[string]dockerNetwork{"shop_default": {}, "bridge": {}, "host": {}, "none": {}, "fleet-example-net": {}}
	scope := dockerScope{workspace: "/workspaces/shop"}
	scope.setSelf(&self)
	for _, tc := range []struct {
		name, project, dir, mount, net string
		dev, shared, sibling           bool
	}{
		{"self", "dev", "/checkout", "", "", false, false, false},
		{"other", "dev", "/checkout", "", "shop_default", true, false, false},
		{"sibling", "dev", "/checkout", "", "", false, true, true},
		{"cache", "shop", "/workspaces/shop/infra", "", "", false, true, false},
		{"fleet-x-buildkit", "dev", "/checkout", "", "", false, false, false},
		{"fleet-x-imgcache", "", "", "", "shop_default", false, false, false},
		{"fleet-x-aptcache", "", "", "", "shop_default", false, false, false},
		{"bind", "", "", "/home/projects/shop", "", false, true, false},
		{"subdir", "", "", "/home/projects/shop/db", "", false, true, false},
		{"bind-prefix", "", "", "/home/projects/shop-other", "", false, false, false},
		{"workspace", "", "/workspaces/shop", "", "", false, true, false},
		{"workspace-prefix", "", "/workspaces/shop-old", "", "", false, false, false},
		{"escape", "", "/workspaces/shop/../private", "", "", false, false, false},
		{"network only", "", "", "", "shop_default", false, false, false},
		{"other project on network", "another", "/workspaces/another", "", "shop_default", false, false, false},
		{"fleet", "", "", "", "fleet-example-net", false, false, false},
		{"default", "", "", "", "bridge", false, false, false},
		{"none", "", "", "", "none", false, false, false},
		{"host", "", "", "", "host", false, false, false},
		{"unknown", "", "", "", "", false, false, false},
	} {
		c := dockerSummary{Names: []string{"/" + tc.name}, Labels: map[string]string{dockerComposeLabel + "project": tc.project, dockerComposeLabel + "project.working_dir": tc.dir}}
		c.ID = tc.name
		c.Mounts = []dockerMount{{Type: "bind", Source: tc.mount}}
		c.NetworkSettings.Networks = map[string]dockerNetwork{tc.net: {}}
		if tc.dev {
			c.Labels[devmeta.LocalFolderLabel] = "/other"
		}
		scope.host = false
		if scope.includes(c) != tc.shared {
			t.Errorf("%s: shared want %t", tc.name, tc.shared)
		}
		scope.host = true
		if scope.includes(c) != tc.sibling {
			t.Errorf("%s: host want %t", tc.name, tc.sibling)
		}
	}
	if dockerUnder("/outside", "/") || dockerUnder("relative", "") {
		t.Fatal("a missing or root workspace is not a scope")
	}
}

func TestDockerSiblingProjectDirectory(t *testing.T) {
	const project, dir = dockerComposeLabel + "project", dockerComposeLabel + "project.working_dir"
	self := dockerInspect{}
	self.ID = "self"
	self.Config.Labels = map[string]string{project: "shop", dir: "/checkout/.devcontainer"}
	scope := dockerScope{workspace: "/workspaces/shop"}
	c := dockerSummary{Labels: map[string]string{project: "shop"}}
	c.ID = "sibling"
	for _, host := range []bool{false, true} {
		scope.host = host
		scope.setSelf(&self)
		for _, root := range []string{"/checkout/.devcontainer", "/unrelated/.devcontainer", ""} {
			c.Labels[dir] = root
			if scope.includes(c) != (root == self.Config.Labels[dir]) {
				t.Errorf("host=%t: same Compose name with directory %q", host, root)
			}
		}
		for _, root := range []string{"/", "/checkout/..", ".devcontainer"} {
			c.Labels[dir] = root
			other := dockerInspect{}
			other.ID, other.Config.Labels = "other", c.Labels
			scope.setSelf(&other)
			if scope.includes(c) || !scope.missingProjectDir() {
				t.Errorf("host=%t: %q scoped two instances with the same project name", host, root)
			}
		}
	}
}

func TestDockerCloneDoesNotOwnSourceSiblings(t *testing.T) {
	// docker commit carries the original Compose labels into fleet clone.
	const project, dir = dockerComposeLabel + "project", dockerComposeLabel + "project.working_dir"
	self := dockerInspect{}
	self.ID = "clone"
	self.Config.Labels = map[string]string{
		devmeta.LocalFolderLabel: "/two/shop", "fleet.clone.image": "fleet-clone",
		project: "shop", dir: "/one/shop/.devcontainer", dockerComposeLabel + "service": "dev",
	}
	self.Mounts = []dockerMount{{Type: "bind", Source: "/two/shop", Destination: "/workspaces/shop"}}
	db := dockerSummary{Labels: map[string]string{project: "shop", dir: "/one/shop/.devcontainer"}}
	db.ID = "source-db"
	for _, host := range []bool{true, false} {
		s := dockerScope{host: host, workspace: "/workspaces/shop"}
		s.setSelf(&self)
		if s.project != "" || s.service != "" || s.includes(db) {
			t.Errorf("host=%t: inherited the source's Compose project", host)
		}
	}
}

func TestDockerJoinedNetworkRequiresScopedOwner(t *testing.T) {
	const project, dir = dockerComposeLabel + "project", dockerComposeLabel + "project.working_dir"
	self := dockerInspect{}
	self.ID = strings.Repeat("a", 64)
	self.Config.Labels = map[string]string{project: "shop", dir: "/checkout"}
	db := dockerSummary{State: "running", Labels: map[string]string{project: "shop", dir: "/checkout"}}
	db.ID = strings.Repeat("b", 64)
	db.NetworkSettings.Networks = map[string]dockerNetwork{"app": {NetworkID: "internal"}}
	api := dockerInspect{}
	api.NetworkSettings.Networks = map[string]dockerNetwork{"app": {NetworkID: "internal", IPAddress: "172.23.0.4"}}
	for _, host := range []bool{false, true} {
		scope := dockerScope{host: host}
		self.HostConfig.NetworkMode = "container:" + db.ID
		scope.setSelf(&self)
		check := func(want string, all ...dockerSummary) {
			t.Helper()
			scope.networks = scope.instanceNetworks(all, nil)
			if got := api.forwardHost(scope); got != want {
				t.Errorf("host=%t: got %q, want %q", host, got, want)
			}
		}
		check("172.23.0.4", db)
		check("")
		db.Labels[dir] = "/other"
		check("", db)
		db.Labels[dir] = "/checkout"
		db.State = "exited"
		check("", db)
		db.State = "running"
		self.HostConfig.NetworkMode = db.ID // a network name, not a joined container
		scope.setSelf(&self)
		check("", db)
	}
}

func TestDockerClusters(t *testing.T) {
	for _, label := range []string{dockerComposeLabel + "hook", dockerComposeLabel + "relay", "org.testcontainers.ryuk", "org.testcontainers.sshd", "org.testcontainers.reaper", "io.kubernetes.container.name"} {
		if !(dockerSummary{Labels: map[string]string{label: "true"}}).hidden() {
			t.Errorf("exposed infrastructure label %q", label)
		}
	}
	for _, tc := range []struct {
		labels map[string]string
		want   string
	}{
		{map[string]string{"created_by.minikube.sigs.k8s.io": "true", "name.minikube.sigs.k8s.io": "demo-m02", "profile.minikube.sigs.k8s.io": "demo"}, "demo"},
		{map[string]string{"io.x-k8s.kind.cluster": "test"}, "kind-test"},
		{map[string]string{"k3d.cluster": "local"}, "k3d-local"},
	} {
		c := dockerSummary{Labels: tc.labels}
		c.NetworkSettings.Networks = map[string]dockerNetwork{"kube": {IPAddress: "10.0.0.2"}}
		n, ok := c.cluster()
		if !ok || n.Name != tc.want || n.Running || !slices.Equal(n.IPs, []string{"10.0.0.2"}) {
			t.Errorf("stopped cluster: %+v", n)
		}
	}
}

func TestDockerTestcontainers(t *testing.T) {
	// Two clients of one shared engine can reuse Ryuk and its session id.
	work := dockerSummary{State: "running", Labels: map[string]string{
		"org.testcontainers": "true", "org.testcontainers.session-id": "common",
	}}
	work.ID = "db"
	self := dockerInspect{}
	self.ID = "dev"
	self.Mounts = []dockerMount{{Type: "bind", Source: "/checkout", Destination: "/src"}}
	s := dockerScope{workspace: "/src"}
	if work.hidden() || !s.includes(work) {
		t.Error("private test database missing")
	}
	s.setSelf(&self)
	work.Mounts = []dockerMount{{Type: "bind", Source: "/checkout/schema.sql"}}
	if work.hidden() || !s.includes(work) {
		t.Error("test database with a checkout bind missing")
	}
	other := work
	other.ID, other.Mounts = "other-db", nil
	s.checkWorkspace([]dockerSummary{work, other})
	if s.includes(other) {
		t.Error("shared Testcontainers session leaked an unrelated database")
	}
	work.Names = []string{"/testcontainers-ryuk-session"}
	if !work.hidden() {
		t.Error("exposed the cleanup helper")
	}
	work.Names, work.State = nil, "exited"
	if !work.hidden() {
		t.Error("kept a finished test database")
	}
}

func TestDockerIdentityAndSockets(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, tail := range []string{"/hostname", "/userdata/hostname"} {
		text := "1 2 3 /var/lib/docker/containers/" + id + tail + " /etc/hostname rw - x fs rw"
		if dockerMountID(strings.NewReader(text)) != id {
			t.Fatalf("mountinfo fallback %q", tail)
		}
	}
	if dockerSelfID(Config{ContainerID: id}) != id {
		t.Fatal("lost instance id")
	}
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("DOCKER_HOST", "ssh://unreachable.example")
	t.Setenv("DOCKER_CONTEXT", "")
	if dockerSocket() != "" {
		t.Fatal("remote DOCKER_HOST should not fall through to the local socket")
	}
	t.Setenv("DOCKER_HOST", "unix:///custom.sock")
	if got, selected, kind := dockerEndpoint(); got != "/custom.sock" || !selected || kind != "" {
		t.Fatalf("explicit endpoint = %q, selected %v, shell kind %q", got, selected, kind)
	}
	t.Setenv("DOCKER_HOST", "")
	meta := filepath.Join(dir, "contexts", "meta", fmt.Sprintf("%x", sha256.Sum256([]byte("mycontext"))))
	if err := os.MkdirAll(meta, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"currentContext":"mycontext"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(meta, "meta.json"), []byte(`{"Endpoints":{"docker":{"Host":"unix:///my/context.sock"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, selected, kind := dockerEndpoint(); got != "/my/context.sock" || !selected || kind != "" {
		t.Fatalf("context endpoint = %q, selected %v, shell kind %q", got, selected, kind)
	}
}

func TestDockerShellSocketKinds(t *testing.T) {
	locations := localSockets("/home/test", "/tmp/private run dir")
	// A system Podman unit can leave /run/podman inaccessible even
	// when it is off. It must not take precedence over either rootless service.
	want := []localSocket{
		{"/var/run/docker.sock", ""}, {"/var/run/docker-host.sock", "host"},
		{"/tmp/private run dir/docker.sock", "runtime"}, {"/tmp/private run dir/podman/podman.sock", "runtime-podman"},
		{"/home/test/.docker/run/docker.sock", "home"}, {"/run/podman/podman.sock", "podman"},
	}
	if !slices.Equal(locations, want) {
		t.Fatalf("unexpected local endpoints or shell kinds: %v", locations)
	}
}

func TestDockerPortAndActionScope(t *testing.T) {
	i := dockerInspect{}
	i.ID = strings.Repeat("a", 64)
	i.State.Status = "running"
	i.NetworkSettings.Ports = map[string][]dockerBinding{
		"80/tcp":  {{HostIP: "0.0.0.0", HostPort: "8080"}, {HostIP: "::", HostPort: "8080"}},
		"443/tcp": {{HostIP: "10.0.0.42", HostPort: "8443"}},
		"888/udp": {{HostIP: "127.0.0.1", HostPort: "8888"}},
	}
	api := new(dockerAPI)
	local := api.describe(context.Background(), &i, dockerScope{shell: true, localPorts: true}, container{}, exitUnobserved).Node
	if !slices.Equal(local.Published, []uint32{8080}) || !slices.Equal(local.Ports, []uint32{80, 443, 888, 8080}) || local.GetShell().GetDockerId() != i.ID {
		t.Fatalf("local ports=%v shell=%v", local.Ports, local.Shell)
	}
	host := api.describe(context.Background(), &i, dockerScope{host: true}, container{}, exitUnobserved).Node
	if len(host.Published) != 0 || host.Shell != nil || slices.Contains(host.Actions, "shell") {
		t.Fatalf("exposed host access: %v", host)
	}
}

func TestStoppedDockerWorker(t *testing.T) {
	started := time.Now().Add(-time.Minute)
	before := container{Started: started, Node: &fleetgrpc.AppNode{Kind: "worker", Runtime: "nodejs"}}
	i := dockerInspect{Path: "node", State: dockerState{Status: "exited", StartedAt: started}}
	d := newDockerAPI("")
	// Docker can still report "running" while the PID is disappearing
	// between the kill and die events.
	i.State.Status = "running"
	stopping := d.describe(t.Context(), &i, dockerScope{}, before, exitUnobserved)
	i.State.Status = "exited"
	for _, tc := range []struct {
		previous container
		want     string
	}{
		{before, "worker"},
		{stopping, "worker"},
		{container{}, "service"},
		{container{Started: started.Add(-time.Hour), Node: before.Node}, "service"},
	} {
		got := d.describe(t.Context(), &i, dockerScope{}, tc.previous, exitUnobserved)
		if got.Node.Kind != tc.want || got.Node.Runtime != "nodejs" {
			t.Errorf("after stop got %v, want %s", got.Node, tc.want)
		}
	}
}

func TestDockerWorkerNeedsListenerEvidence(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	id := strings.Repeat("b", 64)
	if err := os.MkdirAll(filepath.Join(root, "42/net"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "42", path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	const dns = "   0: 0B00007F:A1B2 00000000:0000 0A 0:0 00:00 0 0 0 41\n"
	owner := "0::/docker/" + id + "\n"
	write("cgroup", owner)
	write("net/tcp", header+dns+" 1: 0100007F:C000 0100007F:0050 01 0:0 00:00 0 0 0 43\n")
	write("net/udp", header+strings.Replace(dns, "0A", "07", 1))
	write("net/udp6", header)
	c := container{ID: id, PID: 42, Started: now.Add(-time.Minute), Node: &fleetgrpc.AppNode{
		Name: "worker", Status: "running", Kind: "service", Runtime: "nodejs",
	}}
	check := func(want string) {
		t.Helper()
		c.checkWorker(root, now)
		if c.Node.Kind != want {
			t.Errorf("got %s, want %s", c.Node.Kind, want)
		}
	}
	check("service") // missing IPv6 table
	write("net/tcp6", header)
	check("worker")
	write("net/tcp6", header+" 0: 00000000000000000000000000000000:1F90 00000000:0000 0A 0:0 00:00 0 0 0 42\n")
	check("service") // late, undeclared IPv6 listener
	write("net/tcp6", header)
	write("net/udp6", header+" 0: 00000000000000000000000000000000:0035 00000000:0000 07 0:0 00:00 0 0 0 42\n")
	check("service")
	write("net/udp6", header)
	write("cgroup", "0::/docker/"+strings.Repeat("a", 64)+"\n")
	check("service") // a PID on a different engine
	write("cgroup", "0::/system.slice/docker-"+id+".scope\n")
	c.Node.Ports = []uint32{8080}
	check("service")
	c.Node.Ports, c.Node.Product = nil, "localstack"
	check("service")
	c.Node.Product, c.Node.Kind = "", "job"
	check("job")
	c.Node.Kind, c.Started = "service", now
	check("service")
	c.Started = now.Add(-time.Minute)
	check("worker")
	// The stats tick can race die. Losing the PID is not evidence
	// that the worker grew a listener just before it stopped.
	if err := os.Remove(filepath.Join(root, "42/cgroup")); err != nil {
		t.Fatal(err)
	}
	check("worker")
}

func TestDockerRestartDetails(t *testing.T) {
	for _, tc := range []struct {
		json, reason string
	}{
		{`{"State":{"Status":"restarting","ExitCode":1},"RestartCount":12}`, "Crash loop: exited with code 1, restarted 12 times"},
		{`{"State":{"Status":"exited","ExitCode":23},"RestartCount":5}`, "Exited with code 23, restarted 5 times"},
		{`{"State":{"Status":"restarting","OOMKilled":true,"ExitCode":137},"HostConfig":{"Memory":33554432},"RestartCount":1}`, "OOMKilled (limit 32 MiB): exited with code 137, restarted once"},
	} {
		var i dockerInspect
		if err := json.Unmarshal([]byte(tc.json), &i); err != nil {
			t.Fatal(err)
		}
		n := (&dockerAPI{}).describe(t.Context(), &i, dockerScope{}, container{}, exitUnobserved).Node
		if n.Status != "failing" || n.Reason != tc.reason || n.ExitCode == nil || n.GetRestarts() != i.RestartCount {
			t.Errorf("got %v, want %q", n, tc.reason)
		}
	}
}

func TestDockerHealthTransitionTime(t *testing.T) {
	const started = "2026-01-01T00:00:00Z"
	start, _ := time.Parse(time.RFC3339, started)
	var prev container
	check := func(state string, streak int, checks string, want time.Duration) {
		t.Helper()
		var i dockerInspect
		err := json.Unmarshal(fmt.Appendf(nil, `{"Config":{"Healthcheck":{"Retries":2,"Interval":5000000000}},"State":{
			"Status":"running","StartedAt":%q,"Health":{"Status":%q,"FailingStreak":%d,"Log":%s}}}`,
			started, state, streak, checks), &i)
		if err != nil {
			t.Fatal(err)
		}
		prev = (&dockerAPI{}).describe(t.Context(), &i, dockerScope{}, prev, exitUnobserved)
		if got := prev.Node.GetSince(); got != start.Add(want).UnixMilli() {
			t.Errorf("%s, streak %d: got %v, want %v", state, streak, time.UnixMilli(got), start.Add(want))
		}
	}
	check("unhealthy", 3, `[{"ExitCode":1,"End":"2026-01-01T00:00:06Z"},{"ExitCode":1,"End":"2026-01-01T00:00:12Z"},{"ExitCode":1,"End":"2026-01-01T00:00:18Z"}]`, 12*time.Second)
	check("unhealthy", 6, `[{"ExitCode":1,"End":"2026-01-01T00:00:36Z"}]`, 12*time.Second)
	check("healthy", 0, `[{"ExitCode":0,"End":"2026-01-01T00:00:42Z"}]`, 42*time.Second)
	check("healthy", 0, `[{"ExitCode":0,"End":"2026-01-01T00:00:48Z"}]`, 42*time.Second)
	prev = container{}
	check("unhealthy", 6, `[{"ExitCode":1,"End":"2026-01-01T00:00:36Z"}]`, 16*time.Second)
}
