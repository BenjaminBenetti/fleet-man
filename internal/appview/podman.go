package appview

import (
	"context"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var podmanVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)

// Podman normally has no daemon. Run its local API as the workspace
// user on a private socket for the lifetime of the observation only.
type podmanService struct {
	socket string
	cancel context.CancelFunc
	done   chan struct{}
	retry  time.Time
}

func (s *podmanService) close() {
	if s.cancel != nil {
		s.cancel()
		<-s.done
		_ = os.RemoveAll(filepath.Dir(s.socket))
		s.cancel = nil
	}
}

func (s *podmanService) open(ctx context.Context, cli string) string {
	if s.cancel != nil {
		select {
		case <-s.done:
			s.close()
		default:
			return s.socket
		}
	}
	if time.Now().Before(s.retry) {
		return ""
	}
	s.retry = time.Now().Add(time.Minute)
	dir, err := os.MkdirTemp("/tmp", "fleet-app-podman-")
	if err != nil {
		return ""
	}
	s.socket = filepath.Join(dir, "api.sock")
	// Leave the API up while the taps finish their cleanup.
	child, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(child, cli, "--remote=false", "system", "service", "--time=0", "unix://"+s.socket)
	protectChild(cmd)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if cmd.Start() != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return ""
	}
	s.cancel, s.done = cancel, make(chan struct{})
	go func() { _ = cmd.Wait(); close(s.done) }()
	timeout := time.After(4 * time.Second)
	for {
		if info, err := os.Lstat(s.socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			s.retry = time.Time{} // Only failed starts need the longer backoff.
			return s.socket
		}
		select {
		case <-s.done:
		case <-ctx.Done():
		case <-timeout:
		case <-time.After(25 * time.Millisecond):
			continue
		}
		s.close()
		return ""
	}
}

// Podman's Docker compatibility API requires an image, even for a
// scratch container. Libpod can use a private directory as the rootfs.
// The owner guard also knows this path if we die before the start.
func podmanRoot(token string) string { return "/tmp/.fleet-app-" + token }

func stagePodman(token string) error {
	src, err := os.Open("/proc/self/exe")
	if err != nil {
		return errTap
	}
	defer src.Close()
	f, err := os.OpenFile(podmanRoot(token)+"/fleet", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0555)
	if err != nil {
		return errTap
	}
	_, err = io.Copy(f, src)
	if f.Close() != nil || err != nil {
		return errTap
	}
	return nil
}

func (d *dockerAPI) podmanConfig(ctx context.Context, s tapSpec, token string, relayIPs []netip.Addr) (map[string]any, error) {
	var info struct {
		Host struct {
			Security     struct{ Rootless bool }
			RemoteSocket struct{ Path string }
		}
		Store struct{ RunRoot string }
	}
	if d.get(ctx, "/info", &info) != nil {
		return nil, errTap
	}
	// Rootfs and network namespace paths have to mean the same thing
	// to this helper and the service. Never use a remote connection.
	sock, err := os.Stat(d.socket)
	other, err2 := os.Stat(strings.TrimPrefix(info.Host.RemoteSocket.Path, "unix://"))
	if err != nil || err2 != nil || !os.SameFile(sock, other) {
		return nil, errTap
	}
	cfg := map[string]any{
		"name": s.name(token), "rootfs": podmanRoot(token), "command": []string{"/fleet", "appview", "tap"},
		"stdin": true, "remove": true, "cap_drop": []string{"ALL"}, "no_new_privileges": true,
		"log_configuration": map[string]string{"driver": "none"}, "labels": map[string]string{tapLabel: token},
	}
	if s.alias != "" {
		// Podman cannot connect a container started with --network none.
		// Reserve only the original bridge and addresses at creation.
		// Never add the collector's alias to a relay.
		if len(s.mode) != 64 || !dockerID.MatchString(s.mode) {
			return nil, errTap
		}
		opts := map[string]any{}
		if len(relayIPs) != 0 {
			opts["static_ips"] = relayIPs
		}
		cfg["netns"] = map[string]string{"nsmode": "bridge"}
		cfg["networks"] = map[string]any{s.mode: opts}
		return cfg, nil
	}
	cfg["cap_add"] = []string{"NET_RAW"}
	ns := map[string]string{"nsmode": "host"}
	switch {
	case strings.HasPrefix(s.mode, "container:"):
		ns = map[string]string{"nsmode": "container", "value": strings.TrimPrefix(s.mode, "container:")}
	case s.mode != "host":
		return nil, errTap
	case info.Host.Security.Rootless:
		// A rootless bridge lives in Netavark's own user network
		// namespace. The instance host namespace has no such traffic.
		if !filepath.IsAbs(info.Store.RunRoot) {
			return nil, errTap
		}
		ns = map[string]string{"nsmode": "path", "value": filepath.Join(info.Store.RunRoot, "networks/rootless-netns/rootless-netns")}
	}
	cfg["netns"] = ns
	return cfg, nil
}

// Aardvark answers on the gateway of DNS-enabled Podman bridges.
// Never probe an external resolver or guess a missing network alias.
func (d *dockerAPI) podmanResolver(ctx context.Context, id string) netip.Addr {
	var network struct {
		ID      string
		DNS     bool `json:"dns_enabled"`
		Subnets []struct{ Gateway netip.Addr }
	}
	if len(id) == 64 && dockerID.MatchString(id) && d.get(ctx, "/networks/"+id+"/json", &network) == nil && network.ID == id && network.DNS {
		for _, n := range network.Subnets {
			if n.Gateway.IsGlobalUnicast() {
				return n.Gateway
			}
		}
	}
	return netip.Addr{}
}
