package devcontainer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A remote Docker endpoint must never see /dev paths from the test host.
func fakeDockerGPU(t *testing.T, info string) {
	t.Helper()
	dir := t.TempDir()
	const script = `#!/bin/sh
case "$1" in
	info) printf '%s\n' "$GPU_TEST_INFO";;
	context) echo ssh://example;;
	compose) printf '%s\n' "$GPU_TEST_COMPOSE";;
	*) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GPU_TEST_INFO", info)
}

func TestAcceleratorDiscovery(t *testing.T) {
	fakeDockerGPU(t, "linux runc nvidia")
	ds, reason := Accelerators(context.Background())
	if reason != "" || len(ds) != 1 || ds[0].ID != "nvidia" || ds[0].Name != "NVIDIA GPU (Docker runtime)" {
		t.Fatalf("devices = %v (%s)", ds, reason)
	}
	for _, info := range []string{"", "linux runc", "windows nvidia"} {
		t.Setenv("GPU_TEST_INFO", info)
		if ds, reason := Accelerators(context.Background()); len(ds) != 0 || reason == "" {
			t.Errorf("%q: devices = %v (%s)", info, ds, reason)
		}
	}
}

func TestAcceleratorOverride(t *testing.T) {
	fakeDockerGPU(t, "linux nvidia runc")
	const src = "{\n// settings\n\"image\": \"x\", \"runArgs\": [\"--device=/dev/kvm\", \"--memory=4096m\",],\n}"
	dir, config := writeDevcontainerJSON(t, src)
	scratch := t.TempDir()
	args, note, err := acceleratorOverride(dir, scratch, "auto")
	override := filepath.Join(scratch, "devcontainer.json")
	if err != nil || !strings.Contains(note, "NVIDIA") || !slices.Equal(args, []string{"--config", config, "--override-config", override, "--gpu-availability", "none"}) {
		t.Fatalf("override = %q %q %v", args, note, err)
	}
	want := []string{"--device=/dev/kvm", "--memory=4096m", "--label=fleet.accelerator=nvidia", "--gpus=1", "--env=NVIDIA_DRIVER_CAPABILITIES=compute,utility,graphics,display"}
	if got := runArgsOf(t, override); !slices.Equal(got, want) {
		t.Errorf("override runArgs = %q, want %q", got, want)
	}
	raw, err := os.ReadFile(config)
	if err != nil || string(raw) != src {
		t.Fatalf("original configuration changed: %s, %v", raw, err)
	}
	if info, err := os.Stat(override); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("override should be private: %v %v", info, err)
	}
	if args, note, err := acceleratorOverride(dir, scratch, "renderD199"); err != nil || len(args) != 0 || !strings.Contains(note, "renderD199") {
		t.Fatalf("missing explicit choice should warn, got %q %q %v", args, note, err)
	}
	if _, _, err := acceleratorOverride(dir, scratch, "/dev/sda"); err == nil {
		t.Fatal("arbitrary paths should be rejected")
	}
	if args, note, err := acceleratorOverride("", "", ""); err != nil || len(args) != 0 || note != "" {
		t.Fatalf("disabled accelerator should not need a config, got %q %q %v", args, note, err)
	}
}

func TestAcceleratorKeepsProjectGPU(t *testing.T) {
	for _, own := range []string{`"--runtime=nvidia"`, `"--runtime", "nvidia"`, `"--gpus=all"`, `"--gpus", "1"`, `"--device", "/dev/dri"`,
		`"--device=/dev/dri/renderD128:/dev/dri/renderD128"`, `"--device=/dev/nvidia0"`, `"--device=nvidia.com/gpu=all"`} {
		dir, _ := writeDevcontainerJSON(t, `{"image":"x","runArgs":[`+own+`]}`)
		args, note, err := acceleratorOverride(dir, t.TempDir(), "auto")
		if err != nil || len(args) != 0 || !strings.Contains(note, "project") {
			t.Errorf("project %s: %q %q %v", own, args, note, err)
		}
	}
}

func TestAcceleratorRenderNode(t *testing.T) {
	devices := []Accelerator{{ID: "renderD128"}, {ID: "renderD129", group: "105"}}
	d, found := selectAccelerator(devices, "renderD129")
	if !found || d != devices[1] {
		t.Fatalf("wrong device: %v %v", d, found)
	}
	cfg := make(map[string]any)
	scratch := t.TempDir()
	if _, err := writeGPUOverride(cfg, d, "/ws/devcontainer.json", scratch, gpuOptions{}); err != nil {
		t.Fatal(err)
	}
	args := runArgsOf(t, filepath.Join(scratch, "devcontainer.json"))
	if !slices.Equal(args, []string{"--label=fleet.accelerator=renderD129", "--device=/dev/dri/renderD129:/dev/dri/renderD129:rw", "--group-add=105"}) {
		t.Fatalf("should only attach the selected render node, got %q", args)
	}
}

func TestAcceleratorCompose(t *testing.T) {
	for _, d := range []Accelerator{{ID: "renderD128", group: "105"}, {ID: "nvidia"}} {
		scratch := t.TempDir()
		cfg := map[string]any{"dockerComposeFile": []any{"../compose.yml", "override.yml"}, "service": "workspace"}
		if _, err := writeGPUOverride(cfg, d, "/ws/devcontainer.json", scratch, gpuOptions{}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(scratch, "compose.accelerator.yaml")
		if files := cfg["dockerComposeFile"].([]string); !slices.Equal(files, []string{"../compose.yml", "override.yml", path}) {
			t.Fatalf("changed the existing order of Compose files: %v", files)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Services map[string]json.RawMessage `json:"services"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Services) != 1 || doc.Services["workspace"] == nil {
			t.Fatalf("invalid Compose override %q: %v", raw, err)
		}
		service := string(doc.Services["workspace"])
		if d.ID == "nvidia" {
			if !strings.Contains(service, `"capabilities":["gpu"],"count":1,"driver":"nvidia"`) || !strings.Contains(service, nvidiaCaps) {
				t.Fatalf("expected one NVIDIA GPU, got %s", service)
			}
		} else if !strings.Contains(service, d.mapping()) || !strings.Contains(service, `"group_add":["105"]`) {
			t.Fatalf("missing render device or group in %s", service)
		}
	}
}

func TestAcceleratorClone(t *testing.T) {
	const inspected = `{"Config":{"Labels":{"fleet.accelerator":"nvidia"}},"HostConfig":{"GroupAdd":["105"],"DeviceRequests":[{"Count":1,"Capabilities":[["gpu"]]}]}}`
	var src inspectedContainer
	if err := json.Unmarshal([]byte(inspected), &src); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		args, err := buildCloneRunArgs("image", "/ws", "/workspace", &src, nil)
		if err != nil || slices.Contains(args, "--gpus=1") != want || !strings.Contains(strings.Join(args, " "), "--group-add 105") {
			t.Fatalf("clone args: %q, %v", args, err)
		}
	}
	check(true)
	src.HostConfig.DeviceRequests[0].DeviceIDs = []string{"2"}
	check(false)
	src.HostConfig.DeviceRequests = nil
	check(false)
}

func TestAcceleratorComposePreservesProjectDevices(t *testing.T) {
	fakeDockerGPU(t, "linux nvidia")
	dir, _ := writeDevcontainerJSON(t, `{"dockerComposeFile":"../compose.yaml","service":"work"}`)
	for _, svc := range []string{
		`{"runtime":"nvidia"}`,
		`{"gpus":[{"count":-1}]}`,
		`{"devices":[{"source":"/dev/dri"}]}`,
		`{"deploy":{"resources":{"reservations":{"devices":[{"capabilities":["gpu"]}]}}}}`,
	} {
		t.Setenv("GPU_TEST_COMPOSE", `{"services":{"work":`+svc+`}}`)
		if args, msg, err := acceleratorOverride(dir, t.TempDir(), "auto"); err != nil || msg != projectGPUNote || len(args) != 0 {
			t.Errorf("existing Compose GPU in %s: %v, %q, %v", svc, args, msg, err)
		}
	}
	t.Setenv("GPU_TEST_COMPOSE", `{"services":{"unrelated":{"gpus":[{}]},"work":{"devices":[{"source":"/dev/kvm"}]}}}`)
	if args, msg, err := acceleratorOverride(dir, t.TempDir(), "auto"); err != nil || len(args) == 0 {
		t.Fatalf("unrelated devices or service blocked GPU selection: %q, %v", msg, err)
	}
	t.Setenv("GPU_TEST_COMPOSE", "invalid")
	if args, msg, err := acceleratorOverride(dir, t.TempDir(), "auto"); err != nil || len(args) > 0 || !strings.Contains(msg, "Skipping") {
		t.Fatalf("unresolved Compose should warn and leave the project unchanged: %q, %v", msg, err)
	}
}

func TestAcceleratorKeepsExplicitNVIDIACapabilities(t *testing.T) {
	fakeDockerGPU(t, "linux nvidia")
	for _, src := range []string{
		`{"image":"x","containerEnv":{"NVIDIA_DRIVER_CAPABILITIES":"all"}}`,
		`{"image":"x","runArgs":["--env","NVIDIA_DRIVER_CAPABILITIES=video"]}`,
		`{"image":"x","runArgs":["--env=NVIDIA_DRIVER_CAPABILITIES=all"]}`,
		`{"image":"x","runArgs":["-eNVIDIA_DRIVER_CAPABILITIES=all"]}`,
		`{"service":"work","dockerComposeFile":"compose.yml"}`,
	} {
		t.Setenv("GPU_TEST_COMPOSE", `{"services":{"work":{"environment":{"NVIDIA_DRIVER_CAPABILITIES":"video,utility"}}}}`)
		dir, _ := writeDevcontainerJSON(t, src)
		scratch := t.TempDir()
		if args, note, err := acceleratorOverride(dir, scratch, "nvidia"); err != nil || len(args) == 0 {
			t.Fatalf("cannot attach GPU to %s: %q %v", src, note, err)
		}
		override := "devcontainer.json"
		if strings.Contains(src, "dockerComposeFile") {
			override = "compose.accelerator.yaml"
		}
		body, err := os.ReadFile(filepath.Join(scratch, override))
		if err != nil || strings.Contains(string(body), nvidiaCaps) {
			t.Errorf("project GPU capabilities replaced for %s: %s, %v", src, body, err)
		}
	}
}
