package appview

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestClusterStartRequiresAdvertisedToken(t *testing.T) {
	cluster := &fleetgrpc.AppCluster{Name: "dev", State: "off", CanStart: true, ActionToken: "current"}
	v := NewView(&fleetgrpc.AppSources{Helper: "ready", Clusters: []*fleetgrpc.AppCluster{cluster}})
	c := Command{Op: "action", Action: "start-cluster", Target: "dev", ActionToken: "current"}
	if !v.AllowsCommand(c) {
		t.Fatal("missing start for stopped local cluster")
	}
	for _, state := range []string{"on", "remote"} {
		cluster.State = state
		if v.AllowsCommand(c) {
			t.Fatalf("allowed start of %s cluster", state)
		}
	}
	cluster.State = "off"
	c.ActionToken = "stale"
	if v.AllowsCommand(c) {
		t.Fatal("stale token")
	}
	c.ActionToken = "current"
	cluster.Starting = true
	if v.AllowsCommand(c) {
		t.Fatal("duplicate start")
	}
}

func TestClusterStartCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	r := newRequests(ctx, &wg)
	stopped := make(chan struct{})
	r.start(Command{Op: "action", Action: "start-cluster", ID: 9, Target: "dev"}, target{
		Action: func(ctx context.Context, _ string) error {
			defer close(stopped)
			<-ctx.Done()
			return ctx.Err()
		},
	}, 0)
	r.stop(9)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("start survived cancellation")
	}
}

func TestClusterStartWaitsForWatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	r := newRequests(ctx, &wg)
	ran := make(chan struct{})
	c := &fleetgrpc.AppCluster{Name: "dev", State: "off", CanStart: true, ActionToken: "id"}
	v := NewView(&fleetgrpc.AppSources{Helper: "ready", Clusters: []*fleetgrpc.AppCluster{c}})
	cmd := Command{Op: "action", Action: "start-cluster", ID: 2, Target: "dev", ActionToken: "id"}
	handles := map[string]target{clusterTarget("dev"): {Action: func(context.Context, string) error { close(ran); return nil }}}
	if err := r.begin(cmd, v, handles, func(e Event) error { t.Fatalf("rejected: %+v", e); return nil }); err != nil {
		t.Fatal(err)
	}
	<-ran
	r.clusterProgress(v, nil)
	if c.CanStart || !c.Starting || c.Detail == "" {
		t.Fatalf("start: %v", c)
	}
	first := c.Detail
	r.clusterProgress(v, []clusterNode{{Name: "dev", Running: true}})
	if !c.Starting || c.Detail == first {
		t.Fatalf("waiting: %v", c)
	}
	select {
	case <-r.results:
		t.Fatal("completed before the API was reachable")
	default:
	}
	c.State = "on"
	r.clusterProgress(v, nil)
	select {
	case res := <-r.results:
		if res.event.Error != "" || !res.event.Done {
			t.Fatal(res.event)
		}
	case <-time.After(time.Second):
		t.Fatal("did not confirm cluster ready")
	}
}

func TestClusterStartRevalidatesDockerNodes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("MINIKUBE_HOME", dir)
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("CALL", filepath.Join(dir, "call"))
	const id = "aaaaaaaabbbb"
	for _, name := range []string{"minikube", "k3d"} {
		writeKubeFile(t, filepath.Join(dir, name), `#!/bin/sh
echo "$*" > "$CALL"
echo 'private token' >&2
test -z "$FAIL_START"
`)
	}
	for _, tc := range []struct{ driver, name, label, want string }{
		{"kind", "kind-shop", `"io.x-k8s.kind.cluster":"shop"`, ""},
		{"k3d", "k3d-shop", `"k3d.cluster":"shop"`, "cluster start shop"},
		{"minikube", "shop", `"created_by.minikube.sigs.k8s.io":"true","name.minikube.sigs.k8s.io":"shop"`, "start --profile=shop --driver=docker --keep-context"},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			var replaced, started atomic.Bool
			socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ping":
				case "/info":
					io.WriteString(w, `{"ID":"engine"}`)
				case "/containers/json":
					node := id
					if replaced.Load() {
						node = "bbbbbbbbcccc"
					}
					fmt.Fprintf(w, `[{"Id":%q,"State":"exited","Labels":{%s}}]`, node, tc.label)
				case "/containers/" + id + "/start":
					if tc.driver != "kind" || r.Method != "POST" {
						t.Errorf("unexpected start %s", r.Method)
					}
					started.Store(true)
				default:
					t.Error(r.URL.Path)
				}
			})
			t.Setenv("DOCKER_HOST", "unix://"+socket)
			n := clusterNode{ID: id, Driver: tc.driver, Name: tc.name, Stopped: true}
			in := kubeInput{EngineID: "engine", Nodes: []clusterNode{n}}
			e := kubeEndpoint{name: n.Name, hasNode: true, server: "https://127.0.0.1", detail: "Cluster stopped"}
			p := part{Targets: make(map[string]target)}
			c := &fleetgrpc.AppCluster{Name: n.Name, State: "off"}
			if tc.driver == "minikube" {
				in.offerStart(p, e, c)
				if c.CanStart {
					t.Fatal("would create a new profile")
				}
				profile := filepath.Join(dir, ".minikube", "profiles", "shop")
				if err := os.MkdirAll(profile, 0700); err != nil {
					t.Fatal(err)
				}
				writeKubeFile(t, filepath.Join(profile, "config.json"), `{"Name":"shop","Driver":"docker"}`)
			}
			in.offerStart(p, e, c)
			if !c.CanStart || c.ActionToken == "" {
				t.Fatal(c)
			}
			run := p.Targets[clusterTarget(n.Name)].Action
			replaced.Store(true)
			if err := run(t.Context(), "start-cluster"); err == nil || started.Load() {
				t.Fatal("started a different cluster")
			}
			replaced.Store(false)
			if err := run(t.Context(), "start-cluster"); err != nil {
				t.Fatal(err)
			}
			if tc.driver == "kind" {
				if !started.Load() {
					t.Fatal("node not started")
				}
				return
			}
			data, err := os.ReadFile(os.Getenv("CALL"))
			if err != nil || strings.TrimSpace(string(data)) != tc.want {
				t.Fatalf("args %s: %v", data, err)
			}
			t.Setenv("FAIL_START", "1")
			if err := run(t.Context(), "start-cluster"); err == nil || strings.Contains(err.Error(), "private") {
				t.Errorf("start error %v", err)
			}
		})
	}
}
