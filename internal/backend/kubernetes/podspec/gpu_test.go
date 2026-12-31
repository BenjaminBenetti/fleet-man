package podspec

import (
	"strings"
	"testing"
)

func TestFleetGPU(t *testing.T) {
	const gpu = "nvidia.com/gpu"
	for _, tc := range []struct {
		name, fleet, resource, project, limit, warning, refusal string
	}{
		{name: "off", resource: gpu},
		{name: "auto", fleet: "auto", resource: gpu, limit: "1"},
		{name: "no plugin", fleet: "auto", warning: "software rendering"},
		{name: "Docker DRI", fleet: "renderD128", resource: gpu, warning: "software rendering"},
		{name: "Docker NVIDIA", fleet: "nvidia", resource: gpu, warning: "software rendering"},
		{name: "project only", resource: gpu, project: "3", limit: "3"},
		{name: "project wins", fleet: "auto", resource: gpu, project: "count=2", limit: "2"},
		{name: "matching driver", resource: gpu, project: "driver=nvidia,count=2", limit: "2"},
		{name: "unmatched driver", resource: gpu, project: "driver=amd,count=1", refusal: "no eligible GPU resource"},
		{name: "empty driver", resource: gpu, project: "driver=", refusal: "invalid GPU driver"},
		{name: "multiple drivers", resource: gpu, project: "driver=amd,driver=nvidia", refusal: "invalid GPU driver"},
		{name: "Docker selection leaves project alone", fleet: "nvidia", resource: gpu, project: "2", limit: "2", warning: "project's --gpus"},
		{name: "project all", fleet: "auto", resource: gpu, project: "all", limit: "1", warning: "--gpus all"},
		{name: "project invalid", fleet: "auto", resource: gpu, project: "0", refusal: "invalid GPU count"},
		{name: "project missing plugin", fleet: "auto", project: "all", refusal: "offers no GPU resource"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			if tc.project != "" {
				args = []string{"--gpus", tc.project}
			}
			in := baseInput(args, nil, nil)
			in.Accelerator, in.Facts.GPUResource = tc.fleet, tc.resource
			res, err := Translate(in)
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("error = %v, want %q", err, tc.refusal)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Pod.Resources.Limits[gpu]; got != tc.limit {
				t.Fatalf("GPU limit = %q, want %q", got, tc.limit)
			}
			warnings := strings.Join(res.Pod.Warnings, "\n")
			if !strings.Contains(warnings, tc.warning) || (tc.warning == "" && strings.Contains(warnings, "GPU")) {
				t.Fatalf("warnings = %q, want %q", warnings, tc.warning)
			}
		})
	}
}
