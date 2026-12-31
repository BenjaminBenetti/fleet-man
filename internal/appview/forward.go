package appview

import (
	"bufio"
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/hostrelay"
)

// A published host port and a port on a container's bridge have different
// destinations. Only the helper inside the instance binds the listener.
func (i *dockerInspect) forwardHost(scope dockerScope) string {
	if scope.rootless && (scope.nsenter == "" || i.State.PID <= 0 || scope.shared || scope.host) {
		return ""
	}
	if scope.host && !scope.shared || i.HostConfig.NetworkMode == "host" || i.HostConfig.NetworkMode == "none" {
		return ""
	}
	networks := i.NetworkSettings.Networks
	for _, name := range slices.Sorted(maps.Keys(networks)) {
		n := networks[name]
		if self, ok := scope.networks[name]; scope.shared && !scope.localPorts && (!ok || self.NetworkID != n.NetworkID) {
			continue
		}
		for _, addr := range []string{n.IPAddress, n.GlobalIPv6Address} {
			if ip, err := netip.ParseAddr(addr); err == nil && ip.IsGlobalUnicast() {
				return ip.String()
			}
		}
	}
	return ""
}

// The only sender of a peer address is the daemon's sibling observer.
// ApplicationForward has no address field. Only numeric TCP endpoints
// on the instance's Compose network can reach this path.
func siblingPort(addr string) target {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsGlobalUnicast() || ap.Port() == 0 {
		return target{}
	}
	return target{Forward: func(ctx context.Context, _ uint32, ready func(uint32)) error {
		return forwardDocker(ctx, func() string { return addr }, ready)
	}}
}

func forwardDocker(parent context.Context, address func() string, ready func(uint32)) error {
	return forwardTCP(parent, address, ready, relayTCP)
}

func forwardTCP(parent context.Context, address func() string, ready func(uint32), relay func(context.Context, net.Conn, string)) error {
	addr := address()
	if addr == "" {
		return errors.New("the container or port changed")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("could not open a local port in the instance")
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	context.AfterFunc(ctx, func() { ln.Close() })
	ready(uint32(ln.Addr().(*net.TCPAddr).Port))
	slots := make(chan struct{}, 64)
	for {
		local, err := ln.Accept()
		if err != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			return errors.New("the local port closed")
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			local.Close()
			return ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slots }()
			defer local.Close()
			// Don't dial a recycled address while Docker's event stream
			// is catching up with a restart or network change.
			if address() != addr {
				return
			}
			relay(ctx, local, addr)
		})
	}
}

func relayTCP(ctx context.Context, local net.Conn, addr string) {
	up, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { local.Close(); up.Close() })
	defer stop()
	hostrelay.Splice(local, up)
}

// Rootless bridges are not routable from the instance. Pin the verified
// process directory across exec so PID reuse cannot select a different
// namespace. Only the dial runs there, never the listener or observer.
func (c *container) forwardRootless(ctx context.Context, nsenter string, address func() string, ready func(uint32)) error {
	dir := c.processRoot("/proc")
	if dir == nil {
		return errors.New("cannot access the rootless container network")
	}
	defer dir.Close()
	proc, err := dir.Open(".")
	if err != nil {
		return errors.New("cannot access the rootless container network")
	}
	defer proc.Close()
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return errors.New("cannot access the rootless container network")
	}
	defer exe.Close()
	return forwardTCP(ctx, address, ready, func(ctx context.Context, local net.Conn, addr string) {
		socket, err := local.(*net.TCPConn).File()
		if err != nil {
			return
		}
		defer socket.Close()
		cmd := exec.CommandContext(ctx, nsenter, "-U/proc/self/fd/3/ns/user", "-n/proc/self/fd/3/ns/net",
			"--", "/proc/self/fd/4", "appview", "connect", addr)
		cmd.Stdin, cmd.ExtraFiles = socket, []*os.File{proc, exe}
		cmd.Env = []string{"GOMAXPROCS=1"}
		protectChild(cmd)
		_ = cmd.Run()
	})
}

// ConnectPort joins one accepted TCP socket to a numeric container endpoint.
func ConnectPort(ctx context.Context, socket *os.File, addr string) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsGlobalUnicast() || ap.Port() == 0 {
		return errors.New("invalid container address")
	}
	local, err := net.FileConn(socket)
	if err != nil {
		return err
	}
	defer local.Close()
	relayTCP(ctx, local, addr)
	return nil
}

func (o *kubeObject) tcpPorts() []uint32 {
	var ports []uint32
	for _, container := range o.Spec.Containers {
		for _, p := range container.Ports {
			if p.ContainerPort > 0 && p.ContainerPort <= 65535 && (p.Protocol == "" || p.Protocol == "TCP") {
				ports = append(ports, p.ContainerPort)
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func (t kubeTarget) forward(ctx context.Context, port uint32, ready func(uint32)) error {
	pod, err := t.current(ctx)
	if err != nil || pod.Status.Phase != "Running" || !slices.Contains(pod.tcpPorts(), port) {
		return errKubeChanged
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := t.endpoint.kubectl(child, "--namespace="+t.namespace, "port-forward", "--address=127.0.0.1", "pod/"+t.name, ":"+strconv.Itoa(int(port)))
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return errors.New("could not start kubectl port-forward")
	}
	timeout := time.AfterFunc(20*time.Second, cancel)
	defer timeout.Stop()
	opened := false
	// kubectl lets the kernel choose a free port. Keep draining its
	// per-connection messages until the viewer closes the stream.
	scan := bufio.NewScanner(stdout)
	for scan.Scan() {
		if opened {
			continue
		}
		rest, ok := strings.CutPrefix(scan.Text(), "Forwarding from 127.0.0.1:")
		if !ok {
			continue
		}
		local, remote, ok := strings.Cut(rest, " -> ")
		p, err := strconv.ParseUint(local, 10, 16)
		if !ok || remote != strconv.Itoa(int(port)) || err != nil || p == 0 || !timeout.Stop() {
			break
		}
		opened = true
		ready(uint32(p))
	}
	cancel()
	_ = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if opened {
		return errors.New("the pod port forward ended")
	}
	return errors.New("could not forward the port, check the pod and your permissions")
}
