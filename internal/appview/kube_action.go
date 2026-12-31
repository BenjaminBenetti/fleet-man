package appview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Keep only the observed identities, never the pod template or commands.
type kubeTarget struct {
	client                              kubeClient
	endpoint                            kubeEndpoint
	cluster, namespace, kind, name, uid string
	generation                          int64
	replicas                            uint32
}

func (c kubeClient) target(e kubeEndpoint, cluster string, o *kubeObject) kubeTarget {
	t := kubeTarget{
		client: c, endpoint: e, cluster: cluster, namespace: o.Metadata.Namespace,
		kind: o.Kind, name: o.Metadata.Name, uid: o.Metadata.UID, generation: o.Metadata.Generation,
	}
	if o.Spec.Replicas != nil {
		t.replicas = *o.Spec.Replicas
	}
	return t
}

func (t kubeTarget) token() string {
	e := t.endpoint
	return actionToken(t.cluster, t.uid, e.context, e.route.Cluster, e.route.User, e.server, fmt.Sprint(t.generation), fmt.Sprint(t.replicas))
}

func (t kubeTarget) offer(n *fleetgrpc.AppNode, o *kubeObject) bool {
	switch t.kind {
	case "Deployment", "StatefulSet", "ReplicaSet":
		if o.Spec.Replicas == nil {
			return false
		}
		if t.replicas == 0 {
			n.Actions = append(n.Actions, "start")
		} else {
			n.Actions = append(n.Actions, "stop")
		}
	case "DaemonSet":
		if o.Status.DesiredNumberScheduled == 0 || o.Spec.UpdateStrategy.Type == "OnDelete" {
			return false
		}
	default:
		return false
	}
	if (t.kind == "DaemonSet" || t.replicas > 0 && t.kind != "ReplicaSet") && !o.Spec.Paused && o.Spec.UpdateStrategy.Type != "OnDelete" {
		n.Actions = append(n.Actions, "restart")
	}
	n.ActionToken = t.token()
	return true
}

var errKubeChanged = errors.New("the cluster or workload changed, check the application again")

func (t kubeTarget) current(ctx context.Context) (*kubeObject, error) {
	e := t.endpoint
	r := loadKubeRoutes()
	route, ok := r.contexts[e.context]
	server := r.servers[route.Cluster]
	if !ok || e.remote || !e.hasNode || e.route != route || server.Server != e.server || server.Proxy != "" || r.plugins[route.User] {
		return nil, errKubeChanged
	}
	if uid, err := t.client.uid(ctx); err != nil || uid == "" || uid != t.cluster {
		return nil, errKubeChanged
	}
	base, resource := path.Split(kubeResources[t.kind])
	objectPath := base + "namespaces/" + t.namespace + "/" + resource + "/" + t.name
	var o kubeObject
	if err := t.client.read(ctx, objectPath, &o); err != nil || !o.visible() || o.Metadata.UID != t.uid ||
		o.Metadata.Namespace != t.namespace || o.Metadata.Name != t.name || o.Kind != t.kind ||
		o.Metadata.Generation != t.generation || o.Metadata.ResourceVersion == "" ||
		o.Spec.Replicas != nil && *o.Spec.Replicas != t.replicas {
		return nil, errKubeChanged
	}
	return &o, nil
}

func (t kubeTarget) action(restore uint32) func(context.Context, string) error {
	return func(ctx context.Context, action string) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		o, err := t.current(ctx)
		if err != nil {
			return err
		}
		resource := strings.ToLower(t.kind) + "/" + t.name
		args := []string{"--namespace=" + t.namespace}
		switch action {
		case "start", "stop":
			if o.Spec.Replicas == nil || (t.replicas == 0) != (action == "start") {
				return errKubeChanged
			}
			to := uint32(0)
			if action == "start" {
				to = restore
			}
			args = append(args, "scale", resource, fmt.Sprintf("--replicas=%d", to),
				fmt.Sprintf("--current-replicas=%d", t.replicas), "--resource-version="+o.Metadata.ResourceVersion)
		case "restart":
			// Use the rollout restart patch with identity preconditions.
			// The rollout CLI alone cannot guard a delete/recreate between
			// the read and the write.
			patch, _ := json.Marshal(map[string]any{
				"metadata": map[string]string{"uid": t.uid, "resourceVersion": o.Metadata.ResourceVersion},
				"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
					"annotations": map[string]string{"kubectl.kubernetes.io/restartedAt": time.Now().UTC().Format(time.RFC3339Nano)},
				}}},
			})
			args = append(args, "patch", resource, "--type=merge", "--field-manager=kubectl-rollout", "--patch="+string(patch))
		default:
			return errors.New("unsupported workload action")
		}
		if err := t.endpoint.kubectl(ctx, args...).Run(); err != nil {
			return fmt.Errorf("Kubernetes could not %s the workload, check its state and your permissions", action)
		}
		return nil
	}
}
