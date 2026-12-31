package appview

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestKubeWorkloadActions(t *testing.T) {
	local := kubeEndpoint{name: "dev", context: "dev", server: "https://127.0.0.1:16443", hasNode: true}
	var w kubeObject
	if err := json.Unmarshal([]byte(`{"metadata":{"namespace":"shop","name":"web","uid":"one","generation":9,"resourceVersion":"18"},"spec":{"replicas":3},"status":{"desiredNumberScheduled":2}}`), &w); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind    string
		actions []string
	}{
		{"Deployment", []string{"stop", "restart"}}, {"StatefulSet", []string{"stop", "restart"}},
		{"ReplicaSet", []string{"stop"}}, {"DaemonSet", []string{"restart"}},
		{"Pod", nil}, {"Job", nil}, {"CronJob", nil},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			w.Kind = tc.kind
			check := func(e kubeEndpoint, uid string, want []string) string {
				t.Helper()
				v := kubeClient{}.mapWorkloads(e, uid, map[string]*kubeObject{"one": &w}, nil)
				n := v.Nodes[0]
				var got []string
				for _, a := range n.Actions {
					if a == "stop" || a == "start" || a == "restart" {
						got = append(got, a)
					}
				}
				if !slices.Equal(got, want) || len(want) > 0 && n.ActionToken == "" {
					t.Errorf("got actions %v token %q for %+v, want %v", got, n.ActionToken, e, want)
				}
				return n.ActionToken
			}
			*w.Spec.Replicas = 3
			first := check(local, "cluster", tc.actions)
			remote := local
			remote.remote = true
			check(remote, "cluster", nil)
			check(local, "", nil)
			if slices.Contains(tc.actions, "stop") {
				*w.Spec.Replicas = 0
				if second := check(local, "cluster", []string{"start"}); second == first {
					t.Error("token survived a scale")
				}
			}
		})
	}
}

func TestWorkloadActionRevalidatesBeforeKubectl(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	t.Setenv("KUBECONFIG", config)
	t.Setenv("PATH", dir)
	t.Setenv("OUT", filepath.Join(dir, "args"))
	t.Setenv("HTTPS_PROXY", "https://not-a-local-server")
	writeKubeFile(t, filepath.Join(dir, "kubectl"), `#!/bin/sh
test -z "$HTTPS_PROXY" || exit 1
printf '%s\n' "$*" >> "$OUT"
`)
	writeKubeFile(t, config, `
clusters: [{name: local, cluster: {server: "https://127.0.0.1:6443"}}]
contexts: [{name: dev, context: {cluster: local, user: me}}]
`)
	e := kubeEndpoints(kubeInput{Nodes: []clusterNode{{Name: "local", Running: true}}})[0]
	const object = `{"kind":"Deployment","metadata":{"namespace":"shop","name":"app","uid":"a","generation":3,"resourceVersion":"49"},"spec":{"replicas":2}}`
	var w kubeObject
	if err := json.Unmarshal([]byte(object), &w); err != nil {
		t.Fatal(err)
	}
	c := testKubeClient(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("write on watching proxy %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			io.WriteString(rw, `{"metadata":{"uid":"cluster"}}`)
		case "/apis/apps/v1/namespaces/shop/deployments/app":
			io.WriteString(rw, object)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			rw.WriteHeader(http.StatusNotFound)
		}
	})
	k := c.target(e, "cluster", &w)
	for _, alter := range []func(*kubeTarget){
		func(k *kubeTarget) { k.uid = "replaced" },
		func(k *kubeTarget) { k.generation++ },
		func(k *kubeTarget) { k.replicas = 1 },
		func(k *kubeTarget) { k.cluster = "other" },
		func(k *kubeTarget) { k.endpoint.remote = true },
	} {
		stale := k
		alter(&stale)
		if err := stale.action(2)(t.Context(), "stop"); !errors.Is(err, errKubeChanged) {
			t.Errorf("stale change: %v", err)
		}
	}
	if _, err := os.Stat(os.Getenv("OUT")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ran kubectl for stale target: %v", err)
	}
	for _, action := range []string{"stop", "restart"} {
		if err := k.action(2)(t.Context(), action); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(os.Getenv("OUT"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--context=dev --server=https://127.0.0.1:6443 --namespace=shop scale deployment/app --replicas=0 --current-replicas=2 --resource-version=49", "patch deployment/app", "kubectl.kubernetes.io/restartedAt", `"uid":"a"`, `"resourceVersion":"49"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %q in %s", want, data)
		}
	}
	writeKubeFile(t, config, `
clusters: [{name: local, cluster: {server: "https://127.0.0.1:6443", proxy-url: "https://elsewhere"}}]
contexts: [{name: dev, context: {cluster: local, user: me}}]
`)
	if err := k.action(2)(t.Context(), "restart"); !errors.Is(err, errKubeChanged) {
		t.Errorf("context changed: %v", err)
	}
}

func TestRememberControllerScale(t *testing.T) {
	k := kubeTarget{kind: "StatefulSet", uid: "a", replicas: 4}
	next := func(last ClusterMemory) ClusterMemory {
		return kubeMemory(last, "dev", kubeResult{online: true, uid: "cluster", part: part{Targets: map[string]target{"db": {workload: &k}}}})
	}
	m := next(ClusterMemory{})
	k.replicas = 0
	m = next(m)
	if m.Replicas["a"] != 4 {
		t.Fatal(m)
	}
	k.uid = "b"
	if got := next(m); len(got.Replicas) != 0 {
		t.Fatalf("replaced workload %v", got)
	}
	k.uid = "a"
	m.UID = "other"
	if got := next(m); len(got.Replicas) != 0 {
		t.Fatalf("replaced cluster %v", got)
	}
}
