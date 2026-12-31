package desktop_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
)

// TestDevcontainerAccelerator uses fleetd's real settings and provisioning
// paths. A separate opt-in keeps this hardware test independent of the desktop
// package matrix. Everything, including the daemon's socket, has a fresh HOME.
func TestDevcontainerAccelerator(t *testing.T) {
	node := os.Getenv("FLEET_ACCELERATOR_TEST_RENDER_NODE")
	if node == "" {
		t.Skip("set FLEET_ACCELERATOR_TEST_RENDER_NODE to a local DRM render node")
	}
	ctx := t.Context()
	bin := fleetBinary(t)
	svc := isolatedDaemon(t, bin)
	devices, err := svc.ListAccelerators(ctx, &fleetgrpc.ListAcceleratorsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(devices.GetDevices(), func(d *fleetgrpc.Accelerator) bool {
		return strings.HasPrefix(d.Id, "renderD") && node == "/dev/dri/"+d.Id
	}) {
		t.Fatalf("daemon did not offer %s: %v", node, devices)
	}

	// Use a local template. Comments and unrelated runArgs must survive both
	// the initial override and a rebuild of an edited checkout.
	const file = ".devcontainer/devcontainer.json"
	template := t.TempDir()
	if err := os.Mkdir(filepath.Join(template, ".devcontainer"), 0755); err != nil {
		t.Fatal(err)
	}
	config := func(label string) string {
		return fmt.Sprintf(`{
			// Project settings
			"image": "ubuntu:26.04",
			"remoteUser": "ubuntu",
			"updateRemoteUserUID": false,
			"runArgs": ["--label=project.test=%s"]
		}`, label)
	}
	write := func(dir, label string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(config(label)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(template, "initial")
	name := fmt.Sprintf("gpu-test-%d", os.Getpid())
	ref := name + "/alpha"
	if _, err := svc.CreateFleet(ctx, &fleetgrpc.CreateFleetRequest{Name: name, Remote: "file://" + template}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, bin, "destroy", name).CombinedOutput(); err != nil {
			t.Errorf("destroy test fleet: %v: %s", err, out)
		}
	})
	set := func(id string) {
		t.Helper()
		if _, err := svc.SetFleetSettings(ctx, &fleetgrpc.SetFleetSettingsRequest{
			Fleet: name, Settings: &fleetgrpc.FleetSettings{Accelerator: id, InstanceMemoryLimitGb: 1},
		}); err != nil {
			t.Fatal(err)
		}
	}

	workspace := filepath.Join(fleetpaths.WorkspacesDir(), name, "alpha", name)
	check := func(label, device string) string {
		t.Helper()
		snapshot, err := svc.GetState(ctx, &fleetgrpc.GetStateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		instances := snapshot.GetState().GetFleets()[name].GetInstances()
		if len(instances) != 1 || instances[0].GetContainerId() == "" {
			t.Fatalf("expected one provisioned instance, got %v", instances)
		}
		id := instances[0].GetContainerId()
		inspect := func(format string) string {
			return strings.TrimSpace(run(t, exec.CommandContext(ctx, "docker", "inspect", "--format", format, id)))
		}
		if got := inspect(`{{.HostConfig.Privileged}} {{len .HostConfig.DeviceRequests}} {{.HostConfig.Memory}} {{index .Config.Labels "project.test"}}`); got != "false 0 1073741824 "+label {
			t.Fatalf("unexpected privileged mode, GPU requests, memory limit or project label: %s", got)
		}
		want, path := "", ""
		if device != "" {
			path = node
			want = node + ":" + node + ":rw"
		}
		if got := inspect(`{{range .HostConfig.Devices}}{{.PathOnHost}}:{{.PathInContainer}}:{{.CgroupPermissions}}{{println}}{{end}}`); got != want {
			t.Fatalf("device mappings: got %q, want %q", got, want)
		}
		if got := inspect(`{{index .Config.Labels "fleet.accelerator"}}`); got != device {
			t.Fatalf("accelerator label: got %q, want %q", got, device)
		}
		configPath := filepath.Join(workspace, file)
		if got := inspect(`{{index .Config.Labels "devcontainer.config_file"}}`); got != configPath {
			t.Fatalf("devcontainer config path: got %q, want %q", got, configPath)
		}
		if b, err := os.ReadFile(configPath); err != nil || string(b) != config(label) {
			t.Fatalf("project configuration changed: %v\n%s", err, b)
		}
		// Verify the non-root session's view too, including any bind mounts
		// that would not show up in HostConfig.Devices.
		run(t, exec.CommandContext(ctx, bin, "exec", ref, "--", "sh", "-ec", `
			test "$(id -un)" = ubuntu
			for path in /dev/dri/*; do
				[ ! -e "$path" ] || [ "$path" = "$1" ]
			done
			if [ -n "$1" ]; then
				test -c "$1" && test -r "$1" && test -w "$1"
			fi
		`, "sh", path))
		return id
	}
	// The stock image's regular user has no package manager privileges.
	// Give it the same sudo access normally present in a devcontainer,
	// then check that New session offers Hyprland only with the GPU.
	checkChoices := func(id string, accelerated bool) {
		t.Helper()
		run(t, exec.CommandContext(ctx, "docker", "exec", "-u", "root", id, "sh", "-ec", `
			apt-get update -qq
			DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends sudo
			printf '%s\n' 'ubuntu ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/desktop-test
			chmod 0440 /etc/sudoers.d/desktop-test
		`))
		choices, err := svc.ListDesktopEnvironments(ctx, &fleetgrpc.ListDesktopEnvironmentsRequest{Fleet: name, Instance: "alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(choices.Environments, func(e *fleetgrpc.DesktopEnvironment) bool {
			return e.Id == "hyprland" && (e.UnavailableReason == "") == accelerated
		}) {
			t.Fatalf("Hyprland availability does not match acceleration=%v: %v", accelerated, choices)
		}
	}

	device := filepath.Base(node)
	set(device)
	run(t, exec.CommandContext(ctx, bin, "up", ref))
	first := check("initial", device)
	write(workspace, "edited")
	run(t, exec.CommandContext(ctx, bin, "rebuild", ref))
	second := check("edited", device)
	if second == first {
		t.Fatal("rebuild reused the original container")
	}
	checkChoices(second, true)
	set("")
	check("edited", device) // Settings apply only on creation or rebuild.
	run(t, exec.CommandContext(ctx, bin, "rebuild", ref))
	third := check("edited", "")
	if third == second {
		t.Fatal("disabling acceleration did not replace the container")
	}
	checkChoices(third, false)
}

func isolatedDaemon(t *testing.T, bin string) fleetgrpc.FleetServiceClient {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, key := range []string{"FLEET_GATEWAY", "FLEET_SSH", "FLEET_SERVER", "FLEET_TOKEN", "SSH_AUTH_SOCK"} {
		t.Setenv(key, "")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, "server")
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	ctx, timeout := context.WithTimeout(t.Context(), 15*time.Second)
	defer timeout()
	for {
		conn, err := fleetclient.DialSocket(ctx, fleetpaths.SocketPath())
		if err == nil {
			t.Cleanup(func() { _ = conn.Close() })
			return conn.Service()
		}
		select {
		case <-ctx.Done():
			t.Fatal(err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
