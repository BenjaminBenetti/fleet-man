package devcontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// Accelerator describes one Docker GPU selection. The daemon derives both
// the path and any required supplementary group from a real render node.
type Accelerator struct {
	ID, Name string
	group    string
}

const (
	acceleratorLabel = "fleet.accelerator"
	nvidiaCapsKey    = "NVIDIA_DRIVER_CAPABILITIES"
	nvidiaCaps       = "compute,utility,graphics,display"
	projectGPUNote   = "Keeping the project's GPU configuration"
)

// Accelerators checks the selected Docker engine. A remote engine's /dev
// has no relationship to fleetd's, so only use local nodes over a Unix socket.
func Accelerators(ctx context.Context) ([]Accelerator, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := dockerOutput(ctx, "info", "--format", "{{.OSType}} {{range $name, $value := .Runtimes}}{{$name}} {{end}}")
	if err != nil {
		return nil, "Cannot query the Docker engine on the Fleet daemon."
	}
	fields := strings.Fields(info)
	if len(fields) == 0 || fields[0] != "linux" {
		return nil, "Docker must run Linux containers to attach a GPU."
	}
	endpoint, _ := dockerOutput(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	local := strings.HasPrefix(strings.TrimSpace(endpoint), "unix://")
	var devices []Accelerator
	// NVIDIA's runtime supplies the driver libraries as well as one GPU.
	if slices.Contains(fields[1:], "nvidia") {
		name := "NVIDIA GPU"
		if local {
			if model := localNVIDIAModel(); model != "" {
				name = model
			}
		}
		devices = append(devices, Accelerator{ID: "nvidia", Name: name + " (Docker runtime)"})
	}
	if local {
		devices = append(devices, renderNodes()...)
	}
	if len(devices) == 0 {
		if !local {
			return nil, "The Docker engine is remote. Only the NVIDIA Docker runtime can be detected remotely."
		}
		return nil, "No GPU found. Check the Docker host for a DRM render node or the NVIDIA Container Toolkit."
	}
	return devices, ""
}

// acceleratorOverride passes a private override to the devcontainer CLI. The
// original --config keeps relative paths and devcontainer.config_file labels
// working for later execs. Fleet never commits GPU settings to the checkout.
func acceleratorOverride(workspace, scratch, choice string) (args []string, message string, err error) {
	if choice == "" {
		return nil, "", nil
	}
	if err := fleet.ValidateAccelerator(choice); err != nil {
		return nil, "", err
	}
	configPath, original, err := findDevcontainerJSON(workspace)
	if err != nil {
		return nil, "", fmt.Errorf("read devcontainer for accelerator: %w", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(toStrictJSON(original), &cfg); err != nil || cfg == nil {
		return nil, "", fmt.Errorf("cannot read the devcontainer configuration in %s for GPU attachment", configPath)
	}
	project := projectGPUOptions(cfg)
	if project.requested {
		return nil, projectGPUNote, nil
	}
	if _, compose := cfg["dockerComposeFile"]; compose {
		service, err := composeGPUOptions(cfg, configPath)
		if err != nil {
			return nil, "Cannot check the Compose service's devices. Skipping GPU attachment to preserve the project's configuration.", nil
		}
		if service.requested {
			return nil, projectGPUNote, nil
		}
		project.hasCaps = project.hasCaps || service.hasCaps
	}
	devices, reason := Accelerators(context.Background())
	device, ok := selectAccelerator(devices, choice)
	if !ok {
		if reason == "" {
			reason = fmt.Sprintf("The selected accelerator %q is no longer available on the Docker host.", choice)
		}
		return nil, reason, nil
	}
	args, err = writeGPUOverride(cfg, device, configPath, scratch, project)
	if err != nil {
		return nil, "", err
	}
	return args, "Attaching " + device.Name, nil
}

func selectAccelerator(devices []Accelerator, choice string) (Accelerator, bool) {
	for _, d := range devices {
		if choice == "auto" || choice == d.ID {
			return d, true
		}
	}
	return Accelerator{}, false
}

// Keep explicit GPU and driver settings from the project. For example,
// adding graphics support must not remove a project's video capabilities.
type gpuOptions struct {
	requested bool
	hasCaps   bool
}

func projectGPUOptions(cfg map[string]any) gpuOptions {
	var opt gpuOptions
	env, _ := cfg["containerEnv"].(map[string]any)
	_, opt.hasCaps = env[nvidiaCapsKey]
	args, _ := cfg["runArgs"].([]any)
	for i, a := range args {
		arg, _ := a.(string)
		k, v, hasValue := strings.Cut(arg, "=")
		if !hasValue && i+1 < len(args) {
			v, _ = args[i+1].(string)
		}
		switch k {
		case "--gpus":
			opt.requested = true
		case "--runtime":
			opt.requested = opt.requested || v == "nvidia"
		case "--device":
			path, _, _ := strings.Cut(v, ":")
			opt.requested = opt.requested || gpuPath(path)
		case "-e", "--env":
			key, _, _ := strings.Cut(v, "=")
			opt.hasCaps = opt.hasCaps || key == nvidiaCapsKey
		case "-e" + nvidiaCapsKey:
			opt.hasCaps = true
		}
	}
	return opt
}

func gpuPath(path string) bool {
	return path == "/dev/dri" || strings.HasPrefix(path, "/dev/dri/renderD") ||
		strings.HasPrefix(path, "/dev/nvidia") || strings.Contains(path, ".com/gpu=")
}

func writeGPUOverride(cfg map[string]any, d Accelerator, originalPath, scratch string, project gpuOptions) ([]string, error) {
	if _, ok := cfg["dockerComposeFile"]; ok {
		if err := addComposeGPU(cfg, d, scratch, project); err != nil {
			return nil, err
		}
	} else {
		args, _ := cfg["runArgs"].([]any)
		if cfg["runArgs"] != nil && args == nil {
			return nil, fmt.Errorf("devcontainer runArgs must be a list")
		}
		args = append(args, "--label="+acceleratorLabel+"="+d.ID)
		if d.ID == "nvidia" {
			args = append(args, "--gpus=1")
			if !project.hasCaps {
				args = append(args, "--env="+nvidiaCapsKey+"="+nvidiaCaps)
			}
		} else {
			args = append(args, "--device="+d.mapping())
			if d.group != "" {
				args = append(args, "--group-add="+d.group)
			}
		}
		cfg["runArgs"] = args
	}
	override := filepath.Join(scratch, "devcontainer.json")
	if err := writeGPUConfig(override, cfg); err != nil {
		return nil, err
	}
	// The CLI can add an independent --gpus all from hostRequirements.gpu.
	// A single, explicitly selected device already satisfies the request.
	return []string{"--config", originalPath, "--override-config", override, "--gpu-availability", "none"}, nil
}

func (d Accelerator) mapping() string {
	path := "/dev/dri/" + d.ID
	return path + ":" + path + ":rw"
}

func writeGPUConfig(path string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0600)
}

func composeService(cfg map[string]any) (string, []string, error) {
	service, _ := cfg["service"].(string)
	if service == "" {
		return "", nil, fmt.Errorf("a devcontainer Compose service is required to attach an accelerator")
	}
	var files []string
	switch v := cfg["dockerComposeFile"].(type) {
	case string:
		files = []string{v}
	case []any:
		for _, file := range v {
			name, _ := file.(string)
			files = append(files, name)
		}
	}
	if len(files) == 0 || slices.Contains(files, "") {
		return "", nil, fmt.Errorf("devcontainer dockerComposeFile must name at least one file to attach an accelerator")
	}
	return service, files, nil
}

// Let Compose resolve includes, anchors, profiles and overrides before
// deciding whether the workspace service already has access to a GPU.
// Never log the normalized document, which can contain environment secrets.
func composeGPUOptions(cfg map[string]any, configPath string) (gpuOptions, error) {
	var opt gpuOptions
	service, files, err := composeService(cfg)
	if err != nil {
		return opt, err
	}
	args := []string{"compose", "--profile", "*"}
	for _, name := range files {
		if !filepath.IsAbs(name) {
			name = filepath.Join(filepath.Dir(configPath), name)
		}
		args = append(args, "-f", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := dockerOutput(ctx, append(args, "config", "--format", "json")...)
	if err != nil {
		return opt, err
	}
	var doc struct {
		Services map[string]struct {
			Runtime     string
			Environment map[string]json.RawMessage
			GPUs        []json.RawMessage
			Devices     []struct{ Source string }
			Deploy      struct {
				Resources struct {
					Reservations struct {
						Devices []struct{ Capabilities []string }
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return opt, err
	}
	svc, ok := doc.Services[service]
	if !ok {
		return opt, fmt.Errorf("no Compose service %q", service)
	}
	_, opt.hasCaps = svc.Environment[nvidiaCapsKey]
	opt.requested = len(svc.GPUs) != 0 || svc.Runtime == "nvidia"
	for _, d := range svc.Devices {
		opt.requested = opt.requested || gpuPath(d.Source)
	}
	for _, d := range svc.Deploy.Resources.Reservations.Devices {
		opt.requested = opt.requested || slices.Contains(d.Capabilities, "gpu")
	}
	return opt, nil
}

// Compose accepts JSON as YAML. Layer one small override on the selected
// service only, keeping the existing file order and the base directory.
func addComposeGPU(cfg map[string]any, d Accelerator, scratch string, project gpuOptions) error {
	service, files, err := composeService(cfg)
	if err != nil {
		return err
	}
	settings := map[string]any{"labels": map[string]string{acceleratorLabel: d.ID}}
	if d.ID == "nvidia" {
		if !project.hasCaps {
			settings["environment"] = map[string]string{nvidiaCapsKey: nvidiaCaps}
		}
		gpu := map[string]any{"driver": "nvidia", "count": 1, "capabilities": []string{"gpu"}}
		settings["deploy"] = map[string]any{"resources": map[string]any{"reservations": map[string]any{"devices": []any{gpu}}}}
	} else {
		settings["devices"] = []string{d.mapping()}
		if d.group != "" {
			settings["group_add"] = []string{d.group}
		}
	}
	path := filepath.Join(scratch, "compose.accelerator.yaml")
	if err := writeGPUConfig(path, map[string]any{"services": map[string]any{service: settings}}); err != nil {
		return err
	}
	cfg["dockerComposeFile"] = append(files, path)
	return nil
}
