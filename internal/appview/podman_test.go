package appview

import (
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestPodmanRestartsAfterServiceExit(t *testing.T) {
	// Expose a socket at the path requested by system service. The API
	// process can die without stopping any of Podman's containers.
	t.Setenv("TEST_SOCKET", testDockerSocket(t, http.NotFound))
	cli := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
ln "$TEST_SOCKET" "${5#unix://}" || exit 1
exec sleep 30
`), 0700); err != nil {
		t.Fatal(err)
	}
	var s podmanService
	defer s.close()
	first := s.open(t.Context(), cli)
	if first == "" {
		t.Fatal("service failed to start")
	}
	s.cancel()
	<-s.done
	if next := s.open(t.Context(), cli); next == "" || next == first {
		t.Fatal("a healthy service was treated as a failed launch on reconnect")
	}
}

func TestPodmanTap(t *testing.T) {
	id := strings.Repeat("c", 64)
	for _, enabled := range []bool{true, false} {
		var socket string
		ready := make(chan struct{})
		socket = testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
			<-ready
			switch r.URL.Path {
			case "/_ping":
				w.Header().Set("API-Version", "1.44")
				w.Header().Set("Libpod-API-Version", "6.2.1")
			case "/v6.2.1/libpod/info":
				fmt.Fprintf(w, `{"host":{"security":{"rootless":true},"remoteSocket":{"path":%q}},"store":{"runRoot":"/run/user/1000/containers"}}`, "unix://"+socket)
			case "/v6.2.1/libpod/networks/" + id + "/json":
				fmt.Fprintf(w, `{"id":%q,"dns_enabled":%t,"subnets":[{"gateway":"10.89.0.1","subnet":"10.89.0.0/24"}]}`, id, enabled)
			default:
				t.Errorf("unexpected request: %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		close(ready)
		d := newDockerAPI(socket)
		t.Cleanup(d.client.CloseIdleConnections)
		if d.ping(t.Context()) != nil || d.libpod == nil || d.prefix != "/v1.44" {
			t.Fatal("did not negotiate both API versions")
		}
		cfg, err := d.libpod.podmanConfig(t.Context(), tapSpec{mode: "host"}, "abc", nil)
		if err != nil || cfg["image"] != nil || cfg["rootfs"] != podmanRoot("abc") || cfg["remove"] != true || cfg["no_new_privileges"] != true || cfg["cap_add"].([]string)[0] != "NET_RAW" ||
			cfg["netns"].(map[string]string)["value"] != "/run/user/1000/containers/networks/rootless-netns/rootless-netns" {
			t.Fatal("unsafe passive tap", cfg, err)
		}
		receiver := tapSpec{mode: id, alias: "otel"}
		cfg, err = d.libpod.podmanConfig(t.Context(), receiver, "abc", nil)
		if err != nil || cfg["cap_add"] != nil || cfg["netns"].(map[string]string)["nsmode"] != "bridge" {
			t.Fatal("unsafe receiver", cfg, err)
		}
		ips := []netip.Addr{netip.MustParseAddr("10.89.0.3")}
		if _, err := d.libpod.podmanConfig(t.Context(), tapSpec{mode: "none", alias: "otel"}, "abc", ips); err == nil {
			t.Fatal("a replacement must never attach to a Podman network named none")
		}
		cfg, err = d.libpod.podmanConfig(t.Context(), receiver, "abc", ips)
		want := map[string]any{id: map[string]any{"static_ips": ips}}
		if err != nil || cfg["name"] != receiver.name("abc") || !reflect.DeepEqual(cfg["networks"], want) {
			t.Fatal("relay needs the original address without the alias", cfg, err)
		}
		gateway := d.libpod.podmanResolver(t.Context(), id)
		if gateway.IsValid() != enabled || enabled && gateway != netip.MustParseAddr("10.89.0.1") {
			t.Fatal("wrong network resolver", gateway)
		}
		if enabled {
			s := tapSession{tapSpec: tapSpec{alias: "otel", resolver: gateway}, local: []netip.Addr{netip.MustParseAddr("10.89.0.3")}}
			s.handover.target = make(chan []netip.Addr, 1)
			s.target <- []netip.Addr{netip.MustParseAddr("10.89.0.4")}
			if route := s.approved(t.Context(), time.Now().Add(time.Second)); route == nil || route.Resolver != gateway {
				t.Error("relay must verify the replacement with the same bridge DNS")
			}
		}
		w := captureWatch{plan: capturePlan{specs: map[string]tapSpec{"host": {mode: "host"}}}, retry: map[string]captureRetry{"host": {after: time.Now().Add(time.Minute)}}}
		v := NewView(&fleetgrpc.AppSources{})
		w.apply(v, engineUpdate{api: d, Engine: "own"})
		if !strings.Contains(v.Sources.TelemetryDetail, "Podman") {
			t.Error("wrong engine in capture diagnostic", v.Sources.TelemetryDetail)
		}
	}
}

func TestPodmanShell(t *testing.T) {
	d := &dockerAPI{libpod: &dockerAPI{}}
	i := dockerInspect{Path: "postgres"}
	i.ID = strings.Repeat("f", 64)
	i.State.Status = "running"
	c := d.describe(t.Context(), &i, dockerScope{shell: true}, container{}, exitUnobserved)
	if c.Node.Shell.GetPodmanId() != i.ID || c.Node.Shell.DockerId != "" {
		t.Error("a private Podman target must not invoke docker", c.Node.Shell)
	}
}

func TestPodmanSocketSelection(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("CONTAINER_HOST", "unix:///run/user/12345/podman.sock")
	if got, selected, kind := dockerEndpoint(); got != "/run/user/12345/podman.sock" || !selected || kind != "container-host" {
		t.Errorf("missed local Podman selection for Docker shell: %q, %q", got, kind)
	}
	t.Setenv("CONTAINER_HOST", "ssh://unreachable.invalid")
	if got := dockerSocket(); got != "" {
		t.Errorf("fell through to a different engine: %q", got)
	}
	t.Setenv("DOCKER_HOST", "unix:///selected.sock")
	if got, _, kind := dockerEndpoint(); got != "/selected.sock" || kind != "" {
		t.Errorf("overrode explicit Docker selection: %q, %q", got, kind)
	}
}
