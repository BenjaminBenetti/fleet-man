//go:build !nok8s

package kubernetes

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/kubernetes/devcli"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/kubernetes/podspec"
	"github.com/BenjaminBenetti/fleet-man/internal/kubeshim"
)

func TestGPUResourceSelection(t *testing.T) {
	amd, nvidia := "amd.com/gpu", "nvidia.com/gpu"
	caps := &fleetgrpc.KubeCapabilities{Nodes: []*fleetgrpc.KubeNode{
		{Arch: "amd64", GpuResources: []string{amd}},
		{Arch: "amd64", GpuResources: []string{nvidia}},
		{Arch: "arm64", GpuResources: []string{nvidia}},
		{Arch: "amd64", Cordoned: true, GpuResources: []string{nvidia}},
		{Arch: "amd64", Excluded: "untolerated taint", GpuResources: []string{nvidia}},
		{Arch: "amd64", GpuResources: []string{"arbitrary.example/device", "cpu"}},
	}}
	if got := clusterFacts(Facts{}, "").GPUResource; got != "" {
		t.Errorf("without capabilities selected %q", got)
	}
	c := &creation{req: backend.UpRequest{Accelerator: "auto"}, facts: Facts{Capabilities: caps}}
	for range 2 {
		for _, tc := range []struct{ platform, arch, want string }{
			{"", "", nvidia},         // most eligible nodes
			{"linux/amd64", "", amd}, // stable tiebreaker
			{"", "amd64", amd},       // known image on a mixed cluster
			{"", "arm64", nvidia},
			{"", "s390x", ""},
		} {
			c.facts.Platform = tc.platform
			in := c.input(nil, kubeshim.ImageConfig{Architecture: tc.arch}, &devcli.Config{})
			if in.Facts.GPUResource != tc.want || in.Accelerator != "auto" {
				t.Errorf("platform %q arch %q: resource %q accelerator %q, want %q auto", tc.platform, tc.arch, in.Facts.GPUResource, in.Accelerator, tc.want)
			}
		}
		slices.Reverse(caps.Nodes)
	}
}

func TestProjectGPUDriverOnMixedCluster(t *testing.T) {
	const amd, nvidia = "amd.com/gpu", "nvidia.com/gpu"
	caps := &fleetgrpc.KubeCapabilities{Nodes: []*fleetgrpc.KubeNode{
		{Arch: "amd64", GpuResources: []string{amd}},
		{Arch: "amd64", GpuResources: []string{nvidia}},
		{Arch: "arm64", GpuResources: []string{"gpu.intel.com/xe"}},
		{Arch: "amd64", Excluded: "taint", GpuResources: []string{"gpu.intel.com/i915"}},
	}}
	for _, tc := range []struct {
		fleet, request, resource, count string
	}{
		{"", "driver=nvidia,count=1", nvidia, "1"},
		{"auto", "count=2,driver=nvidia", nvidia, "2"},
		{"auto", "driver=amd,count=1", amd, "1"},
		{"", "count=1", amd, "1"}, // stable tiebreaker without a driver
		{"auto", "driver=intel,count=1", "", ""},
	} {
		t.Run(tc.fleet+"/"+tc.request, func(t *testing.T) {
			c := &creation{req: backend.UpRequest{Accelerator: tc.fleet, WorkspaceDir: "/ws"}, facts: Facts{Capabilities: caps}}
			cfg := &devcli.Config{Merged: []byte(fmt.Sprintf(`{"runArgs":["--gpus",%q]}`, tc.request)), WorkspaceFolder: "/workspaces/ws"}
			capture, err := podspec.PreflightCapture(cfg.Merged, c.req.WorkspaceDir, cfg.WorkspaceFolder)
			if err != nil {
				t.Fatal(err)
			}
			in := c.input(capture, kubeshim.ImageConfig{Architecture: "amd64"}, cfg)
			res, err := podspec.Translate(in)
			if tc.resource == "" {
				if err == nil || !strings.Contains(err.Error(), `no eligible GPU resource for driver "intel"`) {
					t.Fatalf("ineligible driver: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			limits := res.Pod.Resources.Limits
			if limits[tc.resource] != tc.count || (limits[amd] != "" && limits[nvidia] != "") {
				t.Fatalf("limits = %v, want %s=%s", limits, tc.resource, tc.count)
			}
		})
	}
}
