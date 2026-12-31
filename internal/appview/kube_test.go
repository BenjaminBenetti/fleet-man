package appview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

func writeKubeFile(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestKubeEndpoints(t *testing.T) {
	dir := t.TempDir()
	writeKubeFile(t, filepath.Join(dir, "kubectl"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", dir)
	first := writeKubeFile(t, filepath.Join(dir, "first"), `
clusters:
- {name: dev, cluster: {server: "https://192.168.49.2:8443"}}
- {name: kind-dev, cluster: {server: "https://[::1]:65432"}}
- {name: k3d-local, cluster: {server: "https://0.0.0.0:6443"}}
- {name: production, cluster: {server: "https://10.0.0.12"}}
- {name: proxied, cluster: {server: "https://127.0.0.1", proxy-url: "https://example.invalid"}}
- {name: plugin, cluster: {server: "https://localhost"}}
contexts:
- {name: local, context: {cluster: dev}}
- {name: kind-dev, context: {cluster: kind-dev}}
- {name: kind-dev-alias, context: {cluster: kind-dev}}
- {name: k3d-local, context: {cluster: k3d-local}}
- {name: minikube, context: {cluster: production}}
- {name: proxied, context: {cluster: proxied}}
- {name: plugin, context: {cluster: plugin, user: restricted}}
users:
- {name: restricted, user: {exec: {command: never-run}}}
`)
	second := writeKubeFile(t, filepath.Join(dir, "second"), `
clusters:
- {name: production, cluster: {server: "https://127.0.0.1:6443"}}
contexts:
- {name: remote, context: {cluster: production}}
`)
	t.Setenv("KUBECONFIG", first+string(os.PathListSeparator)+second)
	input := kubeInput{Nodes: []clusterNode{
		{Name: "dev-cluster", IPs: []string{"192.168.49.2"}, Running: true},
		{Name: "kind-dev", Running: true}, {Name: "k3d-local", Running: true}, {Name: "off"},
	}}
	endpoints := make(map[string]kubeEndpoint)
	for _, e := range kubeEndpoints(input) {
		endpoints[e.name] = e
	}
	if len(endpoints) != 8 || endpoints["kind-dev"].context != "kind-dev" {
		t.Fatalf("expected one local context per cluster: %+v", endpoints)
	}
	for _, name := range []string{"dev-cluster", "kind-dev", "k3d-local"} {
		if e := endpoints[name]; !e.hasNode || e.server == "" || e.detail != "" || e.remote {
			t.Errorf("local endpoint %q: %+v", name, e)
		}
	}
	for _, name := range []string{"minikube", "proxied", "plugin", "remote"} {
		if e := endpoints[name]; !e.remote || e.server != "" || e.hasNode {
			t.Errorf("unselected endpoint %q: %+v", name, e)
		}
	}
	if off := endpoints["off"]; !off.hasNode || off.detail != "Cluster stopped" || off.server != "" {
		t.Errorf("stopped profile %+v", off)
	}
	input.Contexts = []string{"remote"}
	for _, e := range kubeEndpoints(input) {
		if e.remote && (e.server != "") != (e.name == "remote") {
			t.Errorf("selection leaked: %+v", e)
		}
	}
}

func TestKubeMemoryScaleDownTime(t *testing.T) {
	k := kubeTarget{cluster: "one", kind: "Deployment", uid: "web", generation: 3}
	next := func(last ClusterMemory) ClusterMemory {
		n := &fleetgrpc.AppNode{Id: "web", Status: "stopped", Actions: []string{"start"}, ActionToken: k.token()}
		return kubeMemory(last, "dev", kubeResult{online: true, uid: k.cluster, part: part{Nodes: []*fleetgrpc.AppNode{n}}})
	}
	m := next(ClusterMemory{})
	if m.ScaledDown[k.token()] <= 0 {
		t.Fatal("missing first observation")
	}
	m.ScaledDown[k.token()] = 1234
	if at := next(m).ScaledDown[k.token()]; at != 1234 {
		t.Fatalf("reopened at %d", at)
	}
	k.generation++
	if got := next(m).ScaledDown; len(got) != 1 || got[k.token()] <= 1234 {
		t.Fatalf("reused the previous scale-down: %v", got)
	}
}

func TestKubeMemory(t *testing.T) {
	live := &fleetgrpc.AppNode{Id: "web", Status: "running", Cpu: proto.Float64(1), Actions: []string{"logs", "shell"}, Shell: &fleetgrpc.AppShell{Pod: "web-pod"}, Replicas: &fleetgrpc.AppReplicas{Ready: 1, Want: 1}}
	m := kubeMemory(ClusterMemory{}, "dev", kubeResult{online: true, uid: "one", part: part{Nodes: []*fleetgrpc.AppNode{live}}})
	n := m.Nodes[0]
	if n.Status != "stopped" || n.GetReplicas().Ready != 0 || n.Cpu != nil || n.Shell != nil || len(n.Actions) > 0 || live.Status != "running" || live.Replicas.Ready != 1 {
		t.Fatalf("snapshot %v, live %v", n, live)
	}
	if v := kubeMemory(m, "dev", kubeResult{uid: "two"}); len(v.Nodes) != 0 {
		t.Fatalf("remembered a replaced cluster: %v", v)
	}
	if v := kubeMemory(m, "dev", kubeResult{online: true, uid: "one"}); len(v.Nodes) != 0 {
		t.Fatalf("remembered a deleted workload: %v", v)
	}

	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing"))
	changes := make(chan kubeInput, 6)
	changes <- kubeInput{UnknownNodes: true}
	changes <- kubeInput{Nodes: []clusterNode{{Name: "dev"}}}
	changes <- kubeInput{UnknownNodes: true}
	changes <- kubeInput{Nodes: []clusterNode{{Name: "dev"}}}
	changes <- kubeInput{}
	changes <- kubeInput{Nodes: []clusterNode{{Name: "dev"}}}
	close(changes)
	var views []part
	watchKube(t.Context(), []ClusterMemory{m}, changes, func(p part) { views = append(views, p) })
	if len(views) != 6 || len(views[0].Memory) != 1 || len(views[1].Nodes) != 1 || len(views[2].Memory) != 1 || len(views[3].Nodes) != 1 {
		t.Fatalf("lost cluster during Docker outage: %+v", views)
	}
	if len(views[4].Memory) != 0 || len(views[5].Nodes) != 0 {
		t.Fatalf("remembered a deleted node: %+v", views[4])
	}
}

func testKubeClient(t *testing.T, handle http.HandlerFunc) kubeClient {
	t.Helper()
	server := httptest.NewServer(handle)
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return kubeClient{&http.Client{Transport: transport}}
}

func TestKubeListWatchLogsAndStats(t *testing.T) {
	const meta = `"metadata":{"name":"web","namespace":"shop","uid":"pod"}`
	const pod = `{` + meta + `,"spec":{"nodeName":"dev","containers":[{"name":"main","image":"nginx"}]},"status":{"containerStatuses":[{"name":"main","state":{"running":{}},"ready":true}]}}`
	events := make(chan string)
	client := testKubeClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Host != "localhost" {
			t.Errorf("unexpected request %s %s", r.Method, r.Host)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			io.WriteString(w, `{"metadata":{"uid":"cluster"}}`)
		case "/api/v1/nodes/dev/proxy/stats/summary":
			io.WriteString(w, `{"pods":[{"podRef":{"uid":"pod"},"cpu":{"usageNanoCores":3000},"memory":{"workingSetBytes":123}}]}`)
		case "/api/v1/namespaces/shop/pods/web/log":
			if q.Get("tailLines") != "8" || q.Get("follow") != "true" || q.Get("container") != "main" || q.Get("timestamps") != "true" {
				t.Errorf("bad log query %v", q)
			}
			io.WriteString(w, "2026-01-01T00:00:00Z token=private-value\n")
		case "/apis/apps/v1/daemonsets":
			w.WriteHeader(http.StatusForbidden)
		default:
			if q.Get("watch") != "true" {
				items := ""
				if r.URL.Path == "/api/v1/pods" {
					if q.Get("continue") == "" {
						io.WriteString(w, `{"metadata":{"resourceVersion":"42","continue":"token+/="},"items":[]}`)
						return
					}
					if q.Get("continue") != "token+/=" {
						t.Errorf("wrong pagination cursor: %v", q)
					}
					items = pod
				}
				io.WriteString(w, `{"metadata":{"resourceVersion":"42"},"items":[`+items+`]}`)
				return
			}
			if q.Get("resourceVersion") != "42" {
				t.Errorf("watch did not resume from list %v", q)
			}
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			if r.URL.Path != "/api/v1/pods" {
				<-r.Context().Done()
				return
			}
			for {
				select {
				case <-r.Context().Done():
					return
				case event := <-events:
					io.WriteString(w, event+"\n")
					w.(http.Flusher).Flush()
				}
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	views := make(chan kubeResult)
	go func() {
		defer close(done)
		client.watch(ctx, kubeEndpoint{name: "dev", context: "dev"}, func(v kubeResult) {
			select {
			case views <- v:
			case <-ctx.Done():
			}
		})
	}()
	next := func(event string) kubeResult {
		t.Helper()
		if event != "" {
			select {
			case events <- event:
			case <-ctx.Done():
				t.Fatal("no pod watch")
			}
		}
		select {
		case v := <-views:
			return v
		case <-ctx.Done():
			t.Fatal("missing cluster update")
			return kubeResult{}
		}
	}
	v := next("")
	if !v.online || v.uid != "cluster" || !strings.Contains(v.detail, "permissions") || len(v.Nodes) != 1 || v.Nodes[0].Status != "running" {
		t.Fatalf("first view: %+v", v)
	}
	nodeID := v.Nodes[0].Id
	target := v.Targets[nodeID]
	var lines []*fleetgrpc.AppLogLine
	err := target.Logs(ctx, 8, true, func(line *fleetgrpc.AppLogLine) { lines = append(lines, line) })
	if err != nil || len(lines) != 1 || strings.Contains(lines[0].Text, "private-value") {
		t.Fatalf("logs %v, %v", lines, err)
	}
	var o kubeObject
	if err := json.Unmarshal([]byte(pod), &o); err != nil {
		t.Fatal(err)
	}
	usage := client.stats(ctx, map[string]*kubeObject{"pod": &o})["pod"]
	if usage.Memory.WorkingSetBytes == nil || *usage.Memory.WorkingSetBytes != 123 || usage.CPU.UsageNanoCores == nil || *usage.CPU.UsageNanoCores != 3000 {
		t.Fatalf("stats %+v", usage)
	}
	nextPod := strings.Replace(pod, `"state":{"running":{}},"ready":true`, `"state":{"waiting":{"reason":"CrashLoopBackOff"}},"restartCount":1,"lastState":{"terminated":{"exitCode":2}}`, 1)
	v = next(`{"type":"MODIFIED","object":` + nextPod + `}`)
	if len(v.Nodes) != 1 || v.Nodes[0].Status != "failing" || v.Targets[nodeID].Key == target.Key || v.Nodes[0].Shell != nil {
		t.Fatalf("changed view: %+v", v)
	}
	v = next(`{"type":"DELETED","object":` + pod + `}`)
	if len(v.Nodes) != 0 || len(v.Groups) != 0 || len(v.Targets) != 0 {
		t.Fatalf("after delete: %+v", v)
	}
}

func TestKubeProxyLifetime(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TMPDIR", dir)
	ready := filepath.Join(dir, "started")
	t.Setenv("READY", ready)
	writeKubeFile(t, filepath.Join(dir, "kubectl"), `#!/bin/sh
printf '%s\n' "$$" "$@" > "$READY.tmp"
/bin/mv "$READY.tmp" "$READY"
exec /bin/sleep 20
`)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runKubeProxy(ctx, kubeEndpoint{context: "dev", server: "https://127.0.0.1"}, func(kubeResult) {})
	}()
	var data []byte
	for len(data) == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("proxy failed to start")
		case <-time.After(10 * time.Millisecond):
			data, _ = os.ReadFile(ready)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy did not exit")
	}
	args := strings.Split(string(data), "\n")
	pid, err := strconv.Atoi(args[0])
	if err != nil || pid <= 0 || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatal("proxy was not reaped")
	}
	flags := string(data)
	for _, flag := range []string{"proxy\n", "--unix-socket=", "--context=dev", "--reject-methods=^(POST|PUT|PATCH|DELETE", "--server=https://127.0.0.1"} {
		if !strings.Contains(flags, flag) {
			t.Errorf("missing %s in %s", flag, flags)
		}
	}
	if sockets, _ := filepath.Glob(filepath.Join(dir, "fleet-kube-*")); len(sockets) != 0 {
		t.Errorf("proxy directory left: %v", sockets)
	}
}

func TestStoppedMinikubeKeepsItsReservedIP(t *testing.T) {
	t.Setenv("KUBECONFIG", writeKubeFile(t, filepath.Join(t.TempDir(), "config"), `
clusters:
- {name: minikube, cluster: {server: "https://192.168.49.2:8443"}}
contexts:
- {name: minikube, context: {cluster: minikube}}
`))
	var c dockerSummary
	err := json.Unmarshal([]byte(`{"State":"exited","Names":["/minikube"],
		"Labels":{"created_by.minikube.sigs.k8s.io":"true","name.minikube.sigs.k8s.io":"minikube"},
		"NetworkSettings":{"Networks":{"minikube":{"IPAddress":"","IPAMConfig":{"IPv4Address":"192.168.49.2"}}}}}`), &c)
	if err != nil {
		t.Fatal(err)
	}
	node, ok := c.cluster()
	if !ok {
		t.Fatal("missing minikube node")
	}
	for _, nodes := range [][]clusterNode{{node}, {node, {Name: "minikube", Running: true}}} {
		got := kubeEndpoints(kubeInput{Nodes: nodes})
		if len(got) != 1 || got[0].remote || got[0].detail != "Cluster stopped" {
			t.Fatalf("expected a single stopped cluster, got %+v", got)
		}
	}
	c.State = "running"
	running, _ := c.cluster()
	if len(running.IPs) > 0 {
		t.Fatal("trusted a reserved address without a running endpoint")
	}
}

func TestKubePreviousLogs(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		absent      bool
	}{
		{"running", `{"running":{}}`, false},
		{"exited", `{"terminated":{"exitCode":23}}`, false},
		{"backoff", `{"waiting":{"reason":"CrashLoopBackOff"}}`, false},
		{"rotated", `{"running":{}}`, true},
		{"collected", `{"terminated":{"exitCode":23}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backoff := tc.name == "backoff"
			c := testKubeClient(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				prev := q.Get("previous") == "true"
				if r.Method != "GET" || q.Get("tailLines") != "8" || q.Get("follow") != strconv.FormatBool(!prev) || q.Get("container") != "app" || q.Get("timestamps") != "true" {
					t.Errorf("invalid query: %s", r.URL)
				}
				switch {
				case prev && tc.name == "collected":
					io.WriteString(w, "unable to retrieve container logs for containerd://private")
				case prev && tc.absent:
					http.Error(w, "private", http.StatusBadRequest)
				case prev || backoff:
					io.WriteString(w, "2026-01-01T00:00:00Z old token=private\n")
				default:
					io.WriteString(w, "2026-01-01T00:00:01Z current\n")
				}
			})
			var pod kubeObject
			if err := json.Unmarshal([]byte(`{"kind":"Pod","metadata":{"name":"api","namespace":"dev","uid":"p"},"spec":{"containers":[{"name":"app"}]},"status":{"containerStatuses":[{"name":"app","restartCount":1,"lastState":{"terminated":{"exitCode":23}},"state":`+tc.state+`}]}}`), &pod); err != nil {
				t.Fatal(err)
			}
			v := c.mapWorkloads(kubeEndpoint{}, "cluster", map[string]*kubeObject{"p": &pod}, nil)
			var lines []*fleetgrpc.AppLogLine
			err := v.Targets[v.Nodes[0].Id].Logs(t.Context(), 8, true, func(l *fleetgrpc.AppLogLine) { lines = append(lines, l) })
			if err != nil {
				t.Fatal(err)
			}
			if !tc.absent {
				if len(lines) == 0 || !lines[0].Previous || lines[0].Text != "old token="+hidden {
					t.Fatalf("previous: %v", lines)
				}
				lines = lines[1:]
			}
			if backoff && len(lines) != 0 || !backoff && (len(lines) != 1 || lines[0].Previous || lines[0].Text != "current") {
				t.Fatalf("current: %v", lines)
			}
		})
	}
}

func TestRemoteKubeNamespace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	writeKubeFile(t, filepath.Join(dir, "kubectl"), `#!/bin/sh
test "$*" = "--context=dev auth can-i get pods --subresource=log --quiet --namespace=shop"
`)
	t.Setenv("KUBECONFIG", writeKubeFile(t, filepath.Join(dir, "config"), `
clusters:
- {name: api, cluster: {server: "https://kubernetes.default.svc"}}
contexts:
- {name: bad, context: {cluster: api, namespace: "../another"}}
- {name: dev, context: {cluster: api, namespace: shop}}
`))
	e := kubeEndpoints(kubeInput{Contexts: []string{"dev", "bad"}})
	if len(e) != 2 || !e[1].remote || e[1].detail != "" {
		t.Fatal(e)
	}
	if e[0].detail == "" {
		t.Error("did not reject an invalid namespace")
	}
	client := testKubeClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/namespaces/kube-system" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !strings.Contains(r.URL.Path, "/namespaces/shop/") {
			t.Errorf("requested %s outside the selected namespace", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("watch") == "true" {
			<-r.Context().Done()
			return
		}
		items := ""
		if r.URL.Path == "/api/v1/namespaces/shop/pods" {
			items = `{"metadata":{"name":"web","namespace":"shop","uid":"web"},"spec":{"containers":[{"name":"main","image":"nginx"}]},"status":{"containerStatuses":[{"name":"main","state":{"running":{}},"ready":true}]}}`
			// A proxy that drops the namespace must not widen the map
			// or grant access to a pod in another namespace.
			items += `,{"metadata":{"name":"other","namespace":"outside","uid":"other"}}`
		}
		io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[`+items+`]}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var v kubeResult
	client.watch(ctx, e[1], func(result kubeResult) { v = result; cancel() })
	if !v.online || len(v.Nodes) != 1 || v.Nodes[0].Name != "web" || v.Targets[v.Nodes[0].Id].Logs == nil {
		t.Fatalf("no logs or map on the namespaced account: %+v", v)
	}
	if !strings.Contains(v.detail, "read-only") || v.Targets[v.Nodes[0].Id].Action != nil {
		t.Error("remote cluster must be marked read-only")
	}
	if v.Nodes[0].Shell != nil || !strings.Contains(v.detail, "shell") {
		t.Error("offered pods/exec to an account with no shell permission")
	}
	writeKubeFile(t, filepath.Join(dir, "kubectl"), `#!/bin/sh
test "$*" = "--context=dev auth can-i create pods --subresource=exec --quiet --namespace=shop"
`)
	allowed, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	client.watch(allowed, e[1], func(result kubeResult) { v = result; done() })
	if len(v.Nodes) != 1 || v.Nodes[0].GetShell().GetNamespace() != "shop" || strings.Contains(v.detail, "shell") {
		t.Error("did not offer a shell for an authorized account")
	}
	if v.Targets[v.Nodes[0].Id].Logs != nil || slices.Contains(v.Nodes[0].Actions, "logs") || !strings.Contains(v.detail, "pods/log") {
		t.Error("offered logs to an account with only shell permission")
	}
}
