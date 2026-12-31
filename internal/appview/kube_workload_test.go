package appview

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

func TestKubeWorkloadMap(t *testing.T) {
	// The generated pods, jobs and replica sets of a small application. A
	// retained old job, a deleted owner and a system pod are not app nodes.
	var list []*kubeObject
	if err := json.Unmarshal([]byte(`[
	{"kind":"Deployment","metadata":{"namespace":"shop","name":"storefront","uid":"web"},
	 "spec":{"replicas":2,"template":{"spec":{"containers":[{"name":"web","image":"nginx:alpine","ports":[{"containerPort":80}]}]}}}},
	{"kind":"ReplicaSet","metadata":{"namespace":"shop","name":"storefront-c","uid":"rs","ownerReferences":[{"kind":"Deployment","uid":"web","controller":true}]}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"storefront-c-1","uid":"one","creationTimestamp":"2026-01-02T00:00:00Z","ownerReferences":[{"kind":"ReplicaSet","uid":"rs","controller":true}]},
	 "status":{"phase":"Running","containerStatuses":[{"name":"sidecar","ready":true,"state":{"running":{}}},{"name":"web","ready":true,"state":{"running":{}}}]}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"storefront-c-2","uid":"two","creationTimestamp":"2026-01-02T00:00:00Z","ownerReferences":[{"kind":"ReplicaSet","uid":"rs","controller":true}]},
	 "status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":3,"state":{"running":{}}}]}},
	{"kind":"Deployment","metadata":{"namespace":"shop","name":"reports","uid":"off"},
	 "spec":{"replicas":0,"template":{"spec":{"containers":[{"name":"reports","image":"alpine:3.20","command":["sleep","inf"]}]}}}},
	{"kind":"StatefulSet","metadata":{"namespace":"shop","name":"pg","uid":"pg"},
	 "spec":{"replicas":1,"template":{"spec":{"containers":[{"name":"db","image":"postgres:16","env":[{"name":"POSTGRES_PASSWORD","value":"private-value"}]}]}}}},
	{"kind":"Job","metadata":{"namespace":"shop","name":"seed","uid":"seed"},"status":{"conditions":[{"type":"Complete","status":"True"}]}},
	{"kind":"CronJob","metadata":{"namespace":"shop","name":"nightly","uid":"nightly"},
	 "spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"nightly","image":"alpine:3.20","command":["sh","-c","echo private-value"]}]}}}}}},
	{"kind":"Job","metadata":{"namespace":"shop","name":"nightly-1","uid":"previous","ownerReferences":[{"kind":"CronJob","uid":"nightly","controller":true}]}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"nightly-1-a","uid":"failed","ownerReferences":[{"kind":"Job","uid":"previous","controller":true}]},
	 "status":{"phase":"Failed","containerStatuses":[{"name":"nightly","state":{"terminated":{"exitCode":7}}}]}},
	{"kind":"Job","metadata":{"namespace":"shop","name":"nightly-2","uid":"latest","creationTimestamp":"2026-01-02T00:00:00Z","ownerReferences":[{"kind":"CronJob","uid":"nightly","controller":true}]}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"nightly-2-a","uid":"done","ownerReferences":[{"kind":"Job","uid":"latest","controller":true}]},
	 "status":{"phase":"Succeeded","containerStatuses":[{"name":"nightly","state":{"terminated":{"exitCode":0}}}]}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"removed-ab","uid":"removed-ab","ownerReferences":[{"kind":"ReplicaSet","uid":"gone","controller":true}]}},
	{"kind":"Pod","metadata":{"namespace":"kube-system","name":"dns","uid":"dns"}},
	{"kind":"Pod","metadata":{"namespace":"shop","name":"deleting","uid":"deleting","deletionTimestamp":"2026-01-02T00:00:00Z"}}
	]`), &list); err != nil {
		t.Fatal(err)
	}
	objects := make(map[string]*kubeObject)
	for _, o := range list {
		if o.visible() {
			objects[o.Metadata.UID] = o
		}
	}
	var usage kubeUsage
	usage.CPU.UsageNanoCores, usage.Memory.WorkingSetBytes = proto.Uint64(25_000_000), proto.Uint64(1000)
	stats := map[string]kubeUsage{"one": usage, "two": usage}
	c := kubeClient{}
	e := kubeEndpoint{name: "minikube", context: "profile"}
	view := c.mapWorkloads(e, "cluster", objects, stats)
	if len(view.Groups) != 1 || view.Groups[0].Name != "shop" || view.Groups[0].Where != "minikube" || len(view.Nodes) != 5 {
		t.Fatalf("groups %v, nodes %v", view.Groups, view.Nodes)
	}
	nodes := map[string]*fleetgrpc.AppNode{}
	for _, n := range view.Nodes {
		nodes[n.Name] = n
		if strings.Contains(n.String(), "private-value") {
			t.Fatal("container data reached the map")
		}
	}
	web := nodes["storefront"]
	if web.GetStatus() != "running" || web.Product != "nginx" || !slices.Equal(web.Ports, []uint32{80}) || len(web.Published) != 0 ||
		web.GetReplicas().GetReady() != 2 || web.Replicas.Want != 2 || web.GetRestarts() != 3 || web.GetCpu() != 5 || web.GetMemory() != 2000 ||
		web.GetShell().GetContext() != "profile" || web.Shell.Container != "web" || web.Shell.Pod != "storefront-c-1" || view.Targets[web.Id].Logs == nil {
		t.Fatalf("web: %v", web)
	}
	if n := nodes["reports"]; n.GetStatus() != "stopped" || n.GetReplicas().GetWant() != 0 || len(n.Actions) != 0 {
		t.Fatalf("scaled to zero: %v", n)
	}
	if n := nodes["pg"]; n.GetStatus() != "starting" || n.Product != "postgresql" || n.GetReplicas().GetWant() != 1 {
		t.Fatalf("stateful set: %v", n)
	}
	if n := nodes["seed"]; n.GetStatus() != "completed" || n.Kind != "job" || n.ExitCode == nil {
		t.Fatalf("job: %v", n)
	}
	if n := nodes["nightly"]; n.GetStatus() != "completed" || n.Image != "alpine:3.20" || !slices.Equal(n.Actions, []string{"logs"}) || view.Targets[n.Id].Logs == nil {
		t.Fatalf("cron job: %v", n)
	}
	delete(objects, "web")
	if p := c.mapWorkloads(e, "cluster", objects, stats); len(p.Nodes) != 4 {
		t.Fatalf("deleted deployment reappeared from its children: %v", p.Nodes)
	}
}

func TestKubeCreatedAtZero(t *testing.T) {
	var w kubeWorkload
	w.kubeObject = &kubeObject{}
	if err := json.Unmarshal([]byte(`{"kind":"Deployment","metadata":{"generation":1,"creationTimestamp":"2026-01-02T00:00:00Z"},"spec":{"replicas":0}}`), w.kubeObject); err != nil {
		t.Fatal(err)
	}
	n := &fleetgrpc.AppNode{}
	w.fill(n, nil)
	if n.Status != "stopped" || n.GetSince() != w.Metadata.CreationTimestamp.UnixMilli() {
		t.Fatalf("created at zero: %v", n)
	}
	w.Metadata.Generation++
	n = &fleetgrpc.AppNode{}
	w.fill(n, nil)
	if n.Since != nil {
		t.Fatalf("a later scale-down cannot use creation time: %v", n)
	}
}

func TestKubeDeploymentReadiness(t *testing.T) {
	var deployment kubeObject
	if err := json.Unmarshal([]byte(`{
		"kind":"Deployment",
		"spec":{"template":{"metadata":{"labels":{"app.kubernetes.io/name":"redis"}},
			"spec":{"containers":[{"name":"cache","image":"local/custom","ports":[{"containerPort":6379}]}]}}},
		"status":{"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded","message":"rollout stopped"}]}
	}`), &deployment); err != nil {
		t.Fatal(err)
	}
	w := kubeWorkload{kubeObject: &deployment}
	n := &fleetgrpc.AppNode{}
	w.fill(n, nil)
	if n.Product != "redis" || n.Status != "unhealthy" || n.Replicas.GetWant() != 1 {
		t.Fatalf("stalled rollout: %v", n)
	}
	var pod kubeObject
	if err := json.Unmarshal([]byte(`{"phase":"Running","conditions":[{"type":"Ready","status":"False","message":"GET /ready?password=qa-ready returned 503"}]}`), &pod.Status); err != nil {
		t.Fatal(err)
	}
	w.pods = []*kubeObject{&pod}
	n = &fleetgrpc.AppNode{}
	w.fill(n, nil)
	if n.Reason != "0 of 1 pods ready\nGET /ready?password=qa-ready returned 503\nrollout stopped" {
		t.Fatalf("readiness detail: %q", n.Reason)
	}
}

func TestKubePodHealth(t *testing.T) {
	for _, tc := range []struct {
		name, statusJSON, status, cause string
		exit                            *int32
	}{
		{"crash", `{"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"exitCode":2}}}]}`, "failing", "Crash loop", proto.Int32(2)},
		{"out of memory", `{"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}`, "failing", "Out of memory", proto.Int32(137)},
		{"image", `{"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"ImagePullBackOff"}}}]}`, "failing", "Image pull failed", nil},
		{"initializing", `{"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"ContainerCreating"}}}]}`, "starting", "", nil},
		{"failed init", `{"initContainerStatuses":[{"name":"setup","state":{"terminated":{"exitCode":1}}}]}`, "failing", "", proto.Int32(1)},
		{"succeeded", `{"phase":"Succeeded","containerStatuses":[{"name":"app","state":{"terminated":{"exitCode":0}}}]}`, "completed", "", proto.Int32(0)},
		{"readiness gate", `{"phase":"Running","conditions":[{"type":"Ready","status":"False"}],"containerStatuses":[{"name":"app","ready":true}]}`, "starting", "", nil},
		{"unschedulable", `{"conditions":[{"type":"PodScheduled","reason":"Unschedulable","status":"False"}]}`, "failing", "Cannot schedule", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pod kubeObject
			if err := json.Unmarshal([]byte(tc.statusJSON), &pod.Status); err != nil {
				t.Fatal(err)
			}
			h := pod.health("app")
			if h.status != tc.status || h.cause != tc.cause || (tc.exit == nil) != (h.exit == nil) || (h.exit != nil && *h.exit != *tc.exit) {
				t.Fatalf("got %+v", h)
			}
		})
	}
}

func TestKubeConcurrentContainerFailures(t *testing.T) {
	var pod kubeObject
	if err := json.Unmarshal([]byte(`{
		"metadata":{"creationTimestamp":"2026-01-02T00:00:00Z"},
		"status":{"containerStatuses":[
			{"name":"app","restartCount":3,"state":{"terminated":{"exitCode":23,"finishedAt":"2026-01-02T00:00:30Z"}}},
			{"name":"sidecar","restartCount":1,"state":{"waiting":{"reason":"ImagePullBackOff"}}}
		]}
	}`), &pod); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		h := pod.health("app")
		if h.container.Name != "app" || h.reason != "Exited with code 23, restarted 3 times" || h.cause != "" ||
			h.exit == nil || *h.exit != 23 || h.at.Second() != 30 || h.restarts != 4 {
			t.Fatalf("app failure mixed with sidecar: %+v", h)
		}
		h = pod.health("sidecar")
		if h.container.Name != "sidecar" || h.cause != "Image pull failed" || h.exit != nil ||
			h.at != pod.Metadata.CreationTimestamp || h.restarts != 4 {
			t.Fatalf("image failure mixed with terminated container: %+v", h)
		}
		slices.Reverse(pod.Status.ContainerStatuses)
	}
}

func TestKubeFailureDetails(t *testing.T) {
	for _, tc := range []struct{ status, want string }{
		{`{"phase":"Running","containerStatuses":[{"name":"app","restartCount":4,"state":{"terminated":{"reason":"Error","exitCode":23}},"lastState":{"terminated":{"reason":"Error","exitCode":23}}}]}`, "Crash loop: exited with code 23 (Error), restarted 4 times"},
		{`{"containerStatuses":[{"name":"app","restartCount":12,"state":{"waiting":{"reason":"CrashLoopBackOff","message":"restart delayed"}},"lastState":{"terminated":{"reason":"Error","exitCode":1,"message":"password=private"}}}]}`, "Crash loop: exited with code 1 (Error), restarted 12 times\npassword=private\nrestart delayed"},
		{`{"containerStatuses":[{"name":"app","restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}`, "OOMKilled (limit 64 MiB): exited with code 137, restarted 2 times"},
		{`{"initContainerStatuses":[{"name":"init","state":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}`, "OOMKilled (limit 1 GiB): exited with code 137"},
		{`{"containerStatuses":[{"name":"app","state":{"terminated":{"reason":"Error","exitCode":44}}}]}`, "Error: exited with code 44"},
		{`{"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"ImagePullBackOff","message":"token=private"}}}]}`, "ImagePullBackOff: Kubernetes could not pull the image\ntoken=private"},
		{`{"conditions":[{"type":"PodScheduled","reason":"Unschedulable","status":"False"}]}`, "Unschedulable: no suitable node"},
		{`{"phase":"Failed","reason":"Evicted","message":"\u001b[31mpassword=private\u001b[0m"}`, "Pod failed: Evicted\npassword=private"},
		{`{"phase":"Failed","message":"pod stopped","containerStatuses":[{"name":"app","state":{"terminated":{"reason":"Error","exitCode":1,"message":"password=private"}}}]}`, "Error: exited with code 1\npassword=private\npod stopped"},
	} {
		var pod kubeObject
		if err := json.Unmarshal([]byte(`{"spec":{"restartPolicy":"Always","containers":[{"name":"app","resources":{"limits":{"memory":"64Mi"}}}],"initContainers":[{"name":"init","resources":{"limits":{"memory":"1Gi"}}}]},"status":`+tc.status+"}"), &pod); err != nil {
			t.Fatal(err)
		}
		h := pod.health("app")
		if h.status != "failing" || h.reason != tc.want {
			t.Errorf("got %q, want %q", h.reason, tc.want)
		}
	}
}
