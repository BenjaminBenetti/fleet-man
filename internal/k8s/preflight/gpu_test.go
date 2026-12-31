//go:build !nok8s

package preflight

import (
	"context"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

func TestGPUResourcesOnEligibleNodes(t *testing.T) {
	gpu := func(n *corev1.Node) {
		n.Labels["pool"] = "dev"
		n.Status.Capacity = corev1.ResourceList{"amd.com/gpu": resource.MustParse("4")}
		for name, count := range map[corev1.ResourceName]string{
			"nvidia.com/gpu":                "1",
			"gpu.intel.com/i915":            "3",
			"gpu.intel.com/xe":              "1",
			"nvidia.com/gpu.shared":         "10",
			"amd.com/gpu":                   "0",
			"gpu.intel.com/i915_monitoring": "1",
			"example.com/gpu":               "4",
		} {
			n.Status.Allocatable[name] = resource.MustParse(count)
		}
	}
	c := newCluster(t,
		sizedNode("ready", "4", "8Gi", gpu),
		sizedNode("cordoned", "4", "8Gi", gpu, cordon),
		sizedNode("tainted", "4", "8Gi", gpu, controlPlane),
		sizedNode("other-pool", "4", "8Gi", gpu, func(n *corev1.Node) { n.Labels["pool"] = "other" }),
		sizedNode("windows", "4", "8Gi", gpu, func(n *corev1.Node) { n.Labels[corev1.LabelOSStable] = "windows" }),
		sizedNode("not-ready", "4", "8Gi", gpu, func(n *corev1.Node) {
			n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}
		}),
	)
	tgt := target(c, fleet.KubeCluster{NodeSelector: map[string]string{"pool": "dev"}})
	nodes := Full(context.Background(), tgt, nil).Capabilities.GetNodes()
	if len(nodes) != 6 {
		t.Fatalf("nodes = %v", nodes)
	}
	for _, n := range nodes {
		var want []string
		if n.Name == "ready" {
			want = []string{"gpu.intel.com/i915", "gpu.intel.com/xe", "nvidia.com/gpu", "nvidia.com/gpu.shared"}
		}
		if !slices.Equal(n.GpuResources, want) {
			t.Errorf("%s GPUs = %v, want %v", n.Name, n.GpuResources, want)
		}
	}
}
