package appview

import (
	"context"
	"crypto/sha256"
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
		s.apply(n, exit)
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
	self.Config.Labels = map[string]string{dockerComposeLabel + "project": "dev"}
	self.Mounts = []dockerMount{{Type: "bind", Source: "/home/projects", Destination: "/workspaces"}}
	self.NetworkSettings.Networks = map[string]dockerNetwork{"shop_default": {}, "bridge": {}, "host": {}, "none": {}, "fleet-example-net": {}}
	scope := dockerScope{workspace: "/workspaces/shop"}
	scope.setSelf(&self)
	for _, tc := range []struct {
		name, project, dir, mount, net string
		dev, shared, sibling           bool
	}{
		{"self", "dev", "", "", "", false, false, false},
		{"other", "dev", "", "", "shop_default", true, false, false},
		{"sibling", "dev", "", "", "", false, true, true},
		{"cache", "shop", "/workspaces/shop/infra", "", "", false, true, false},
		{"fleet-x-buildkit", "dev", "", "", "", false, false, false},
		{"fleet-x-imgcache", "", "", "", "shop_default", false, false, false},
		{"fleet-x-aptcache", "", "", "", "shop_default", false, false, false},
		{"bind", "", "", "/home/projects/shop", "", false, true, false},
		{"subdir", "", "", "/home/projects/shop/db", "", false, true, false},
		{"bind-prefix", "", "", "/home/projects/shop-other", "", false, false, false},
		{"workspace", "", "/workspaces/shop", "", "", false, true, false},
		{"workspace-prefix", "", "/workspaces/shop-old", "", "", false, false, false},
		{"escape", "", "/workspaces/shop/../private", "", "", false, false, false},
		{"network", "", "", "", "shop_default", false, true, false},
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

func TestDockerClusters(t *testing.T) {
	for _, label := range []string{dockerComposeLabel + "hook", dockerComposeLabel + "relay", "org.testcontainers", "io.kubernetes.container.name"} {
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
	if got := dockerSocket(); got != "/custom.sock" {
		t.Fatalf("socket=%q", got)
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
	if got := dockerSocket(); got != "/my/context.sock" {
		t.Fatalf("context socket=%q", got)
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
