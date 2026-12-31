package appview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// kubectl handles credentials and TLS in the instance. Its socket lives in
// a private directory and rejects writes, even from another local process.
func watchKubeCluster(ctx context.Context, e kubeEndpoint, publish func(kubeResult)) {
	for ctx.Err() == nil {
		runKubeProxy(ctx, e, publish)
		if ctx.Err() != nil {
			return
		}
		publish(kubeResult{detail: "Fleet could not read the cluster. Check the context and credentials with kubectl."})
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (e kubeEndpoint) kubectl(ctx context.Context, args ...string) *exec.Cmd {
	flags := []string{"--context=" + e.context}
	if !e.remote {
		// Pin the local address even if kubeconfig changes between checking
		// the context and kubectl opening it.
		flags = append(flags, "--server="+e.server)
	}
	cmd := exec.CommandContext(ctx, "kubectl", append(flags, args...)...)
	protectChild(cmd)
	if !e.remote {
		cmd.Env = append(os.Environ(), "HTTPS_PROXY=", "https_proxy=", "HTTP_PROXY=", "http_proxy=")
	}
	return cmd
}

func runKubeProxy(ctx context.Context, e kubeEndpoint, publish func(kubeResult)) {
	dir, err := os.MkdirTemp("", "fleet-kube-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "proxy")
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := e.kubectl(child, "proxy", "--unix-socket="+socket,
		"--reject-methods=^(POST|PUT|PATCH|DELETE|CONNECT|TRACE)$")
	if cmd.Start() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		cancel()
		close(done)
	}()
	defer func() { cancel(); <-done }()
	deadline := time.After(4 * time.Second)
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		select {
		case <-child.Done():
			return
		case <-deadline:
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 5 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := kubeClient{&http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	client.watch(child, e, publish)
}

type kubeClient struct{ *http.Client }

var errKubeForbidden = errors.New("cluster access denied")
var errKubeNotFound = errors.New("cluster resource unavailable")

func (c kubeClient) get(ctx context.Context, path string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	r, err := c.Do(request)
	if err != nil {
		return nil, err
	}
	if r.StatusCode == http.StatusOK {
		return r.Body, nil
	}
	r.Body.Close()
	switch r.StatusCode {
	case http.StatusForbidden:
		return nil, errKubeForbidden
	case http.StatusNotFound:
		return nil, errKubeNotFound
	}
	return nil, errors.New("cluster request failed")
}

func (c kubeClient) read(ctx context.Context, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := c.get(ctx, path)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(io.LimitReader(body, 32<<20)).Decode(into)
}

func (c kubeClient) logTarget(pod *kubeObject, container kubeContainerStatus) target {
	path := "/api/v1/namespaces/" + url.PathEscape(pod.Metadata.Namespace) + "/pods/" + url.PathEscape(pod.Metadata.Name) + "/log"
	waiting := container.State.Waiting != nil
	previous := container.RestartCount > 0 || container.LastState.Terminated != nil
	return target{
		Key: fmt.Sprintf("%s/%s/%d", pod.Metadata.UID, container.Name, container.RestartCount),
		Logs: func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			query := fmt.Sprintf("?timestamps=true&container=%s&tailLines=%d", url.QueryEscape(container.Name), tail)
			read := func(ctx context.Context, flags string, old bool) error {
				body, err := c.get(ctx, path+query+flags)
				if err != nil {
					return errors.New("cannot read the pod log")
				}
				defer body.Close()
				return readLogStream(ctx, body, logSource{kube: true, previous: old}, emit)
			}
			if previous {
				// The kubelet may have collected the previous run. Never
				// let it block access to the current log or follow it.
				prior, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := read(prior, "&previous=true&follow=false", true)
				cancel()
				// During backoff the default endpoint returns that same
				// terminated run. The watch will reconnect on restart.
				if waiting && err == nil {
					return nil
				}
			}
			return read(ctx, fmt.Sprintf("&follow=%t", follow), waiting)
		},
	}
}

// A list's resourceVersion starts its watch without a gap. Relist that
// resource alone on disconnect, timeout or an expired resourceVersion.
var kubeResources = map[string]string{
	"Pod":         "/api/v1/pods",
	"Deployment":  "/apis/apps/v1/deployments",
	"ReplicaSet":  "/apis/apps/v1/replicasets",
	"StatefulSet": "/apis/apps/v1/statefulsets",
	"DaemonSet":   "/apis/apps/v1/daemonsets",
	"Job":         "/apis/batch/v1/jobs",
	"CronJob":     "/apis/batch/v1/cronjobs",
}

type kubeEvent struct {
	kind   string
	list   []*kubeObject
	err    error
	Type   string
	Object *kubeObject
}

// A pod list can be large even for a few dozen replicas. Publish the
// replacement only when every page of the snapshot has arrived.
func (c kubeClient) list(ctx context.Context, path string) ([]*kubeObject, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var items []*kubeObject
	var cursor string
	for {
		var page struct {
			Metadata struct{ ResourceVersion, Continue string }
			Items    []*kubeObject
		}
		if err := c.read(ctx, path+"?limit=200&continue="+url.QueryEscape(cursor), &page); err != nil {
			return nil, "", err
		}
		items = append(items, page.Items...)
		cursor = page.Metadata.Continue
		if cursor == "" {
			return items, page.Metadata.ResourceVersion, nil
		}
	}
}

func (c kubeClient) resource(ctx context.Context, kind, path string, send func(kubeEvent)) {
	for ctx.Err() == nil {
		list, version, err := c.list(ctx, path)
		send(kubeEvent{kind: kind, list: list, err: err})
		delay := time.Second
		if err == nil {
			c.events(ctx, kind, path+"?watch=true&timeoutSeconds=120&resourceVersion="+url.QueryEscape(version), send)
		} else {
			delay = time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (c kubeClient) events(ctx context.Context, kind, path string, send func(kubeEvent)) {
	ctx, cancel := context.WithTimeout(ctx, 130*time.Second)
	defer cancel()
	body, err := c.get(ctx, path)
	if err != nil {
		return
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	for ctx.Err() == nil {
		event := kubeEvent{kind: kind}
		if dec.Decode(&event) != nil || event.Type == "ERROR" || event.Object == nil {
			return
		}
		switch event.Type {
		case "ADDED", "MODIFIED", "DELETED":
			send(event)
		}
	}
}

func (c kubeClient) uid(ctx context.Context) (string, error) {
	var ns kubeObject
	err := c.read(ctx, "/api/v1/namespaces/kube-system", &ns)
	if errors.Is(err, errKubeForbidden) {
		// A context may allow reading workloads but not namespaces. Show the
		// live data, with no remembered view or guessed cluster identity.
		return "", nil
	}
	if err == nil && !kubeName.MatchString(ns.Metadata.UID) {
		return "", errors.New("missing cluster identity")
	}
	return ns.Metadata.UID, err
}

// Listing pods, reading logs and opening shells are separate permissions.
// Only check a selected remote context, outside the read-only proxy.
func (e kubeEndpoint) podAccess(ctx context.Context) (shell, logs bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	scope := "--all-namespaces"
	if e.route.Namespace != "" {
		scope = "--namespace=" + e.route.Namespace
	}
	check := func(verb, subresource string) bool {
		return e.kubectl(ctx, "auth", "can-i", verb, "pods", "--subresource="+subresource, "--quiet", scope).Run() == nil
	}
	var wg sync.WaitGroup
	wg.Go(func() { shell = check("create", "exec") })
	logs = check("get", "log")
	wg.Wait()
	return shell, logs
}

func (c kubeClient) watch(parent context.Context, endpoint kubeEndpoint, publish func(kubeResult)) {
	uid, err := c.uid(parent)
	if err != nil {
		return
	}
	var checkAccess time.Time
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	events := make(chan kubeEvent)
	var namespace string
	if endpoint.remote {
		namespace = endpoint.route.Namespace
	}
	for kind, resource := range kubeResources {
		// A pod's credentials may grant list and watch only in the
		// selected namespace. Do not try a cluster-wide list first.
		if namespace != "" {
			resource = path.Join(path.Dir(resource), "namespaces", namespace, path.Base(resource))
		}
		wg.Go(func() {
			c.resource(ctx, kind, resource, func(e kubeEvent) {
				select {
				case events <- e:
				case <-ctx.Done():
				}
			})
		})
	}

	objects := make(map[string]*kubeObject)
	denied := make(map[string]bool)
	var stats map[string]kubeUsage
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var flush <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			if e.Object == nil {
				if e.err != nil && !errors.Is(e.err, errKubeForbidden) && !errors.Is(e.err, errKubeNotFound) {
					// An unreachable API does not mean every workload was
					// deleted. Leave the last good map in memory.
					return
				}
				denied[e.kind] = e.err != nil
				for id, o := range objects {
					if o.Kind == e.kind {
						delete(objects, id)
					}
				}
			} else {
				if namespace != "" && e.Object.Metadata.Namespace != namespace {
					continue
				}
				delete(objects, e.Object.Metadata.UID)
				if e.Type != "DELETED" {
					e.list = []*kubeObject{e.Object}
				}
			}
			for _, o := range e.list {
				if o != nil && (namespace == "" || o.Metadata.Namespace == namespace) && o.visible() {
					o.Kind = e.kind
					objects[o.Metadata.UID] = o
				}
			}
			if flush == nil && len(denied) == len(kubeResources) {
				flush = time.After(75 * time.Millisecond)
			}
			continue
		case <-tick.C:
			if next, err := c.uid(ctx); err != nil {
				return
			} else if next != uid {
				publish(kubeResult{uid: next, detail: "Cluster changed"})
				return
			}
			if !endpoint.remote {
				stats = c.stats(ctx, objects)
			}
			if len(denied) != len(kubeResources) {
				continue
			}
		case <-flush:
			flush = nil
		}
		if endpoint.remote && !time.Now().Before(checkAccess) {
			endpoint.remoteShell, endpoint.remoteLogs = endpoint.podAccess(ctx)
			checkAccess = time.Now().Add(30 * time.Second)
		}
		v := kubeResult{part: c.mapWorkloads(endpoint, uid, objects, stats), uid: uid, online: true}
		if endpoint.remote {
			v.detail = "Remote clusters are read-only. Fleet cannot control workloads, forward ports or collect telemetry there."
			if !endpoint.remoteShell {
				v.detail += " Opening a shell needs create permission on pods/exec."
			}
			if !endpoint.remoteLogs {
				v.detail += " Reading logs needs get permission on pods/log."
			}
		}
		for _, blocked := range denied {
			if blocked {
				v.detail = strings.TrimSpace(v.detail + " Some workloads could not be read. Check list and watch permissions for this context.")
				break
			}
		}
		publish(v)
	}
}

type kubeUsage struct {
	CPU    struct{ UsageNanoCores *uint64 }
	Memory struct{ WorkingSetBytes *uint64 }
}

// Local clusters often have no metrics-server. The node summary is best
// effort and does not need any software installed in the user's pods.
func (c kubeClient) stats(ctx context.Context, objects map[string]*kubeObject) map[string]kubeUsage {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	byPod := make(map[string]kubeUsage)
	seen := make(map[string]bool)
	for _, o := range objects {
		node := o.Spec.NodeName
		if !kubeName.MatchString(node) || seen[node] {
			continue
		}
		seen[node] = true
		var summary struct {
			Pods []struct {
				PodRef struct{ UID string }
				kubeUsage
			}
		}
		if c.read(ctx, "/api/v1/nodes/"+url.PathEscape(node)+"/proxy/stats/summary", &summary) == nil {
			for _, p := range summary.Pods {
				byPod[p.PodRef.UID] = p.kubeUsage
			}
		}
	}
	return byPod
}
