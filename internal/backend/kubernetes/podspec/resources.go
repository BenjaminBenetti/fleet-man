package podspec

import (
	"encoding/csv"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// resourceAsks is what the run's resource options asked for, in base units
// (bytes, millicores, microseconds); zero is not asked.
type resourceAsks struct {
	memLimit       int64
	memReservation int64
	cpuLimit       int64
	cpuQuota       int64
	cpuPeriod      int64
	gpus           int64
	gpuResource    string
}

func (t *translation) optMemory(vals []string) Outcome {
	n, err := dockerBytes(last(vals))
	if err != nil || n <= 0 {
		t.refuse(refuseOption("memory", fmt.Sprintf("invalid memory limit %q", last(vals))))
		return ""
	}
	t.res.memLimit = n
	return ""
}

func (t *translation) optMemoryReservation(vals []string) Outcome {
	n, err := dockerBytes(last(vals))
	if err != nil || n <= 0 {
		t.refuse(refuseOption("memory-reservation", fmt.Sprintf("invalid memory reservation %q", last(vals))))
		return ""
	}
	t.res.memReservation = n
	return ""
}

func (t *translation) optCPUs(vals []string) Outcome {
	m, err := dockerCPUMillis(last(vals))
	if err != nil || m <= 0 {
		t.refuse(refuseOption("cpus", fmt.Sprintf("invalid CPU count %q", last(vals))))
		return ""
	}
	if _, quota := t.run.Value("cpu-quota"); quota {
		t.refuse(refuseOption("cpus", "--cpus and --cpu-quota cannot both be set"))
		return ""
	}
	t.res.cpuLimit = m
	return ""
}

func (t *translation) optCPUPeriod(vals []string) Outcome {
	n, err := strconv.ParseInt(last(vals), 10, 64)
	if err != nil || n < 1000 || n > 1000000 {
		t.refuse(refuseOption("cpu-period", fmt.Sprintf("invalid CPU period %q: between 1000 and 1000000 microseconds", last(vals))))
		return ""
	}
	t.res.cpuPeriod = n
	if _, quota := t.run.Value("cpu-quota"); !quota {
		// A period alone changes nothing on docker either.
		return Ignore
	}
	return ""
}

func (t *translation) optCPUQuota(vals []string) Outcome {
	n, err := strconv.ParseInt(last(vals), 10, 64)
	if err != nil || (n != -1 && n < 1000) {
		t.refuse(refuseOption("cpu-quota", fmt.Sprintf("invalid CPU quota %q: at least 1000 microseconds, or -1", last(vals))))
		return ""
	}
	if n == -1 {
		return Ignore
	}
	t.res.cpuQuota = n
	return ""
}

func (t *translation) optGPUs(vals []string) Outcome {
	v := last(vals)
	n, driver, err := parseGPURequest(v)
	if err != nil {
		t.refuse(refuseOption("gpus", err.Error()))
		return ""
	}
	resource := t.in.Facts.GPUResource
	if driver != "" && GPUDriver(resource) != driver {
		resource = t.in.Facts.GPUResourceByDriver[driver]
		if resource == "" {
			t.refuse(refuseOption("gpus", fmt.Sprintf("--gpus %s: %s offers no eligible GPU resource for driver %q", v, t.clusterName(), driver)))
			return ""
		}
	}
	if resource == "" {
		t.refuse(refuseOption("gpus", fmt.Sprintf("--gpus %s: %s offers no GPU resource on its nodes", v, t.clusterName())))
		return ""
	}
	if n < 0 {
		t.warn("--gpus %s: a pod asks for a number of GPUs; it gets one", v)
		n = 1
	}
	t.res.gpus, t.res.gpuResource = n, resource
	return ""
}

// IsGPUResource identifies device-plugin resources offering general GPU
// access. In particular, an Intel monitoring resource is not a graphics
// device, and a node's arbitrary extended resources are not GPU choices.
func IsGPUResource(name string) bool {
	return GPUDriver(name) != ""
}

// GPUDriver returns the driver of a supported device plugin, or "".
func GPUDriver(name string) string {
	switch name {
	case "nvidia.com/gpu", "nvidia.com/gpu.shared":
		return "nvidia"
	case "amd.com/gpu":
		return "amd"
	case "gpu.intel.com/i915", "gpu.intel.com/xe":
		return "intel"
	}
	return ""
}

// A project's --gpus has already been interpreted by optGPUs and wins over
// a fleet default. Auto requests one device by resource limit only. The
// scheduler assigns a device, no host path or privileged access is needed.
func (t *translation) fleetGPU() {
	if t.in.Accelerator == "" {
		return
	}
	if _, requested := t.run.Value("gpus"); requested {
		if t.in.Accelerator != "auto" {
			t.warn("Kubernetes cannot select Docker device %q. Using the project's --gpus request", t.in.Accelerator)
		}
		return
	}
	switch {
	case t.in.Accelerator != "auto":
		t.warn("Kubernetes cannot select Docker device %q. Using software rendering. Choose Auto to request a cluster GPU", t.in.Accelerator)
	case t.in.Facts.GPUResource == "":
		t.warn("No GPU device plugin with allocatable GPUs was detected on eligible nodes of %s. Using software rendering", t.clusterName())
	default:
		t.res.gpus, t.res.gpuResource = 1, t.in.Facts.GPUResource
	}
}

// parseGPURequest reads docker's --gpus: "all", a count, or a list of options
// (count=N, device=a,b, driver=..., capabilities=...). -1 is all.
func parseGPURequest(v string) (int64, string, error) {
	if v == "all" {
		return -1, "", nil
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 {
			return 0, "", fmt.Errorf("invalid GPU count %q", v)
		}
		return n, "", nil
	}
	fields, err := csv.NewReader(strings.NewReader(v)).Read()
	if err != nil {
		return 0, "", fmt.Errorf("invalid --gpus %q: %v", v, err)
	}
	count := int64(-1)
	var driver string
	for _, field := range fields {
		key, val, _ := strings.Cut(field, "=")
		switch key {
		case "count":
			if val == "all" {
				count = -1
				continue
			}
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil || n <= 0 {
				return 0, "", fmt.Errorf("invalid GPU count %q", val)
			}
			count = n
		case "device":
			count = int64(len(strings.Split(val, ",")))
		case "driver":
			if val == "" || driver != "" {
				return 0, "", fmt.Errorf("invalid GPU driver in --gpus %q", v)
			}
			driver = val
		case "capabilities", "options":
		default:
			return 0, "", fmt.Errorf("invalid --gpus %q", v)
		}
	}
	return count, driver, nil
}

// finishResources decides the dev container's requests and limits and the
// instance disk:
//
//   - requests are the connection's (default 500m CPU, 2Gi), raised to
//     hostRequirements (clamped to the largest node) and to
//     --memory-reservation;
//   - -m and --cpus (or --cpu-quota) are the limits;
//   - without -m the fleet's memory limit is the limit, clamped to the
//     namespace's LimitRange maximum (fleetMemoryLimit), and the request is
//     lowered to it as to -m;
//   - without either the memory limit is the connection's memory_limit
//     (default 8Gi, "0" none), clamped to the namespace's LimitRange maximum
//     and never below the memory request (memoryLimit);
//   - without --cpus or --cpu-quota the CPU limit is the connection's
//     resources.cpu_limit (default none), never below the CPU request;
//   - on GKE Autopilot limits equal requests, and the memory request is
//     raised to the connection's autopilot_memory (default 4Gi);
//   - the disk is disk_size (default 50Gi), raised to
//     hostRequirements.storage.
func (t *translation) finishResources() {
	t.fleetGPU()
	cl := t.cluster
	cpuReq, ok := t.setting("resources.cpu_request", cl.Resources.CPURequest, fleet.DefaultKubeCPURequest, quantityMillis)
	if !ok {
		return
	}
	memReq, ok := t.setting("resources.memory_request", cl.Resources.MemoryRequest, fleet.DefaultKubeMemoryRequest, quantityBytes)
	if !ok {
		return
	}
	disk, ok := t.setting("disk_size", cl.DiskSize, fleet.DefaultKubeDiskSize, quantityBytes)
	if !ok {
		return
	}
	maxCPU, maxMem := t.largestNode()

	if hr := t.merged.HostRequirements; hr != nil {
		if hr.CPUs > 0 {
			want := int64(math.Ceil(hr.CPUs * 1000))
			if maxCPU > 0 && want > maxCPU {
				t.warn("hostRequirements.cpus %s: the largest node has %s allocatable; the pod requests that", strconv.FormatFloat(hr.CPUs, 'f', -1, 64), formatMillis(maxCPU))
				want = maxCPU
			}
			cpuReq = max(cpuReq, want)
		}
		if want, err := hr.size(hr.Memory); err != nil {
			t.refuse(&Refusal{Code: CodeSettings, Reason: fmt.Sprintf("hostRequirements.memory: %v", err)})
		} else if want > 0 {
			if maxMem > 0 && want > maxMem {
				t.warn("hostRequirements.memory %s: the largest node has %s allocatable; the pod requests that", formatBytes(want), formatBytes(maxMem))
				want = maxMem
			}
			memReq = max(memReq, want)
		}
		if want, err := hr.size(hr.Storage); err != nil {
			t.refuse(&Refusal{Code: CodeSettings, Reason: fmt.Sprintf("hostRequirements.storage: %v", err)})
		} else {
			disk = max(disk, want)
		}
		if hr.wantsGPU() && t.res.gpus == 0 {
			if t.in.Facts.GPUResource == "" {
				t.warn("hostRequirements.gpu: the devcontainer needs a GPU, and the pod gets none (%s offers no GPU resource)", t.clusterName())
			} else {
				t.warn("hostRequirements.gpu: the devcontainer needs a GPU, and the pod gets none. Choose Auto to request a cluster GPU")
			}
		}
	}
	memReq = max(memReq, t.res.memReservation)

	memLimit := t.res.memLimit
	cpuLimit := t.res.cpuLimit
	if t.res.cpuQuota > 0 {
		period := t.res.cpuPeriod
		if period == 0 {
			period = 100000
		}
		cpuLimit = (t.res.cpuQuota*1000 + period - 1) / period
	}
	if t.res.memReservation > 0 && memLimit > 0 && t.res.memReservation > memLimit {
		t.refuse(refuseOption("memory-reservation", "the memory reservation is larger than the memory limit (-m)"))
		return
	}
	// The fleet's limit stands in for -m rather than for memory_limit: the
	// user set it on this fleet to keep one instance from taking the node,
	// so it holds on Autopilot too, and a request above it is lowered rather
	// than lifting the limit to the request, which would undo the cap.
	limitName := "-m"
	if memLimit == 0 && t.in.InstanceMemoryLimit > 0 {
		memLimit, limitName = t.fleetMemoryLimit(), "the fleet's memory limit"
	}

	if t.in.Facts.Autopilot {
		autopilot, ok := t.setting("resources.autopilot_memory", cl.Resources.AutopilotMemory, fleet.DefaultKubeAutopilotMemory, quantityBytes)
		if !ok {
			return
		}
		switch {
		case memLimit > 0:
			memReq = memLimit
		default:
			memReq = max(memReq, autopilot)
		}
		if cpuLimit > 0 {
			cpuReq = cpuLimit
		}
		memLimit, cpuLimit = memReq, cpuReq
		t.warn("GKE Autopilot: limits equal requests (%s CPU, %s memory); a process past the memory is OOM-killed, which restarts the pod", formatMillis(cpuReq), formatBytes(memReq))
	} else {
		if memLimit == 0 {
			if memLimit, ok = t.memoryLimit(memReq); !ok {
				return
			}
		}
		if cpuLimit == 0 && cl.InstanceCPULimit() != "" {
			want, ok := t.setting("resources.cpu_limit", cl.Resources.CPULimit, "", quantityMillis)
			if !ok {
				return
			}
			cpuLimit = max(want, cpuReq)
		}
	}

	if memLimit > 0 && memReq > memLimit {
		t.warn("%s %s: the memory request is lowered from %s to the limit", limitName, formatBytes(memLimit), formatBytes(memReq))
		memReq = memLimit
	}
	if cpuLimit > 0 && cpuReq > cpuLimit {
		opt := "cpus"
		if t.res.cpuQuota > 0 {
			opt = "cpu-quota"
		}
		v, _ := t.run.Value(opt)
		t.warn("%s: the CPU request is lowered from %s to the limit, %s", flagText(opt, v), formatMillis(cpuReq), formatMillis(cpuLimit))
		cpuReq = cpuLimit
	}

	r := &t.spec.Resources
	r.Requests = map[string]string{"cpu": formatMillis(cpuReq), "memory": formatBytes(memReq)}
	if memLimit > 0 || cpuLimit > 0 || t.res.gpus > 0 {
		r.Limits = map[string]string{}
	}
	if memLimit > 0 {
		r.Limits["memory"] = formatBytes(memLimit)
	}
	if cpuLimit > 0 {
		r.Limits["cpu"] = formatMillis(cpuLimit)
	}
	if t.res.gpus > 0 {
		r.Limits[t.res.gpuResource] = strconv.FormatInt(t.res.gpus, 10)
	}
	if disk == mustBytes(cl.DiskSize, fleet.DefaultKubeDiskSize) {
		t.spec.DiskSize = orDefault(cl.DiskSize, fleet.DefaultKubeDiskSize)
	} else {
		t.spec.DiskSize = formatBytes(disk)
	}
}

// fleetMemoryLimit is the fleet's memory limit, clamped to the namespace's
// LimitRange maximum, which would refuse the pod otherwise.
func (t *translation) fleetMemoryLimit() int64 {
	want := t.in.InstanceMemoryLimit
	if ceiling, err := quantityBytes(t.in.Facts.LimitRangeMemoryMax); err == nil && ceiling < want {
		t.warn("LimitRange: maximum memory %s → memory limit clamped from %s (the fleet's memory limit)", formatBytes(ceiling), formatBytes(want))
		want = ceiling
	}
	return want
}

// memoryLimit is the memory limit of a dev container that requests req and
// sets no -m: the connection's memory_limit, clamped to the namespace's
// LimitRange maximum (which would refuse the pod otherwise) and never below
// req, which a pod the maximum cannot fit is refused for at admission. With
// memory_limit off it is 0, the LimitRange's default then applying, unless
// that default is below req, which the API refuses: the limit is req then.
func (t *translation) memoryLimit(req int64) (int64, bool) {
	cl, facts := t.cluster, t.in.Facts
	if cl.InstanceMemoryLimit() == "" {
		if injected, err := quantityBytes(facts.LimitRangeMemoryLimit); err == nil && injected < req {
			t.warn("LimitRange: default memory limit %s is below the %s request → fleet sets %s (memory_limit is off on %s)", formatBytes(injected), formatBytes(req), formatBytes(req), t.clusterName())
			return req, true
		}
		return 0, true
	}
	want, ok := t.setting("memory_limit", cl.MemoryLimit, fleet.DefaultKubeMemoryLimit, quantityBytes)
	if !ok {
		return 0, false
	}
	if ceiling, err := quantityBytes(facts.LimitRangeMemoryMax); err == nil && ceiling < want {
		if ceiling >= req {
			t.warn("LimitRange: maximum memory %s → memory limit clamped from %s (memory_limit on %s)", formatBytes(ceiling), formatBytes(want), t.clusterName())
		}
		want = ceiling
	}
	return max(want, req), true
}

// setting reads a connection setting (or its default) with parse; a
// setting that does not parse is refused.
func (t *translation) setting(name, value, def string, parse func(string) (int64, error)) (int64, bool) {
	n, err := parse(orDefault(value, def))
	if err != nil {
		t.refuse(&Refusal{Code: CodeSettings, Reason: fmt.Sprintf("%s's %s %q: %v", t.clusterName(), name, value, err)})
		return 0, false
	}
	return n, true
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// mustBytes reads a size setting that setting already read successfully.
func mustBytes(v, def string) int64 {
	n, _ := quantityBytes(orDefault(v, def))
	return n
}

// largestNode returns the most allocatable CPU (millicores) and memory
// (bytes) of the nodes that can run the image; 0 when unknown.
func (t *translation) largestNode() (cpu, mem int64) {
	arch := t.in.Image.Architecture
	for _, n := range t.in.Facts.Nodes {
		if arch != "" && n.Arch != "" && n.Arch != arch {
			continue
		}
		if c, err := quantityMillis(n.AllocatableCPU); err == nil {
			cpu = max(cpu, c)
		}
		if m, err := quantityBytes(n.AllocatableMemory); err == nil {
			mem = max(mem, m)
		}
	}
	return cpu, mem
}

func (t *translation) optPlatform(vals []string) Outcome {
	v := last(vals)
	parts := strings.Split(v, "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] != "linux" || parts[1] == "" {
		t.refuse(refuseOption("platform", fmt.Sprintf("--platform %s: the nodes run linux/<arch>", v)))
		return ""
	}
	if a := t.in.Image.Architecture; a != "" && a != parts[1] {
		t.refuse(refuseOption("platform", fmt.Sprintf("--platform %s, but the image is linux/%s", v, a)))
		return ""
	}
	t.nodeSelector = map[string]string{archLabel: parts[1]}
	return ""
}

// The node labels a pod is pinned with.
const (
	archLabel = "kubernetes.io/arch"
	osLabel   = "kubernetes.io/os"
)

// finishNodeSelector pins the pod to linux nodes of the image's
// architecture, with the connection's node_selector; a node_selector that
// pins another architecture is refused.
func (t *translation) finishNodeSelector() {
	sel := map[string]string{osLabel: "linux"}
	if a := t.in.Image.Architecture; a != "" {
		sel[archLabel] = a
	}
	for k, v := range t.nodeSelector {
		sel[k] = v
	}
	for _, k := range sortedKeys(t.cluster.NodeSelector) {
		v := t.cluster.NodeSelector[k]
		if have, ok := sel[k]; ok && have != v {
			t.refuse(&Refusal{Code: CodeSettings, Reason: fmt.Sprintf("%s's node_selector %s=%s conflicts with the image, which needs %s=%s", t.clusterName(), k, v, k, have)})
			continue
		}
		sel[k] = v
	}
	t.spec.NodeSelector = sel
}
