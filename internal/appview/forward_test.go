package appview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestDockerForwardablePorts(t *testing.T) {
	i := dockerInspect{}
	i.ID = "aaaabbbbcccc"
	i.State.Status = "running"
	i.State.StartedAt = time.Now()
	i.Config.ExposedPorts = map[string]struct{}{"80/tcp": {}, "53/udp": {}, "8080/tcp": {}}
	i.NetworkSettings.Ports = map[string][]dockerBinding{"80/tcp": {{HostIP: "127.0.0.1", HostPort: "9000"}}, "443/tcp": nil, "53/udp": nil}
	i.NetworkSettings.Networks = map[string]dockerNetwork{"app": {IPAddress: "172.23.0.3"}}
	d := &dockerAPI{}
	check := func(scope dockerScope, want ...uint32) {
		t.Helper()
		c := d.describe(t.Context(), &i, scope, container{}, exitUnobserved)
		n := c.Node
		if !slices.Equal(n.Forwardable, want) || slices.Contains(n.Actions, "forward") != (len(want) > 0) || len(want) > 0 && n.ActionToken == "" {
			t.Errorf("forwardable %v, want %v: %v", n.Forwardable, want, n)
		}
	}
	check(dockerScope{localPorts: true}, 443, 8080)
	check(dockerScope{shared: true})
	check(dockerScope{shared: true, networks: map[string]dockerNetwork{"app": {}}}, 80, 443, 8080)
	check(dockerScope{host: true})
	i.State.Status = "exited"
	check(dockerScope{localPorts: true})
	i.State.Status = "running"
	i.NetworkSettings.Networks = nil
	check(dockerScope{localPorts: true})
}

func TestKubeForwardablePorts(t *testing.T) {
	var pod kubeObject
	err := json.Unmarshal([]byte(`{"kind":"Pod","metadata":{"name":"app","namespace":"shop","uid":"p"},"spec":{"containers":[{"name":"api","ports":[{"containerPort":8080},{"containerPort":5353,"protocol":"UDP"}]},{"name":"sidecar","ports":[{"containerPort":9000,"protocol":"TCP"}]}]},"status":{"phase":"Running","containerStatuses":[{"name":"api","state":{"running":{}},"ready":true}]}}`), &pod)
	if err != nil {
		t.Fatal(err)
	}
	e := kubeEndpoint{hasNode: true, context: "dev", server: "https://127.0.0.1"}
	nodes := func() *fleetgrpc.AppNode {
		v := kubeClient{}.mapWorkloads(e, "cluster", map[string]*kubeObject{"p": &pod}, nil)
		return v.Nodes[0]
	}
	n := nodes()
	if !slices.Equal(n.Forwardable, []uint32{8080, 9000}) || !slices.Contains(n.Actions, "forward") || n.ActionToken == "" {
		t.Fatal(n)
	}
	e.remote = true
	if n := nodes(); len(n.Forwardable) > 0 {
		t.Fatal(n)
	}
	e.remote = false
	pod.Status.ContainerStatuses = nil
	if n := nodes(); len(n.Forwardable) > 0 {
		t.Fatal(n)
	}
}

func TestDockerForwardClosesActiveConnections(t *testing.T) {
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready, done := make(chan uint32, 1), make(chan error, 1)
	go func() {
		done <- forwardDocker(ctx, func() string { return upstream.Addr().String() }, func(port uint32) { ready <- port })
	}()
	var addr string
	select {
	case p := <-ready:
		addr = net.JoinHostPort("127.0.0.1", fmt.Sprint(p))
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("port not ready")
	}
	local, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	deadline, _ := ctx.Deadline()
	upstream.(*net.TCPListener).SetDeadline(deadline)
	remote, err := upstream.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	local.SetDeadline(deadline)
	remote.SetDeadline(deadline)
	if _, err := io.WriteString(local, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := local.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(remote); err != nil || string(b) != "hello" {
		t.Fatalf("half-close %q: %v", b, err)
	}
	if _, err := io.WriteString(remote, "world"); err != nil {
		t.Fatal(err)
	}
	var b [5]byte
	if _, err := io.ReadFull(local, b[:]); err != nil || string(b[:]) != "world" {
		t.Fatalf("reply %q: %v", b, err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("exit %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("active connection prevented shutdown")
	}
	if _, err := local.Read(b[:]); err != io.EOF {
		t.Fatalf("listener left open: %v", err)
	}
	if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("accepted after cancellation")
	}
}

func TestForwardableComposeSibling(t *testing.T) {
	i := dockerInspect{}
	i.ID = "aaaabbbbcccc"
	i.State.Status = "running"
	i.Config.ExposedPorts = map[string]struct{}{"80/tcp": {}}
	i.NetworkSettings.Networks = map[string]dockerNetwork{"app": {IPAddress: "172.24.1.4"}}
	scope := dockerScope{host: true, shared: true, networks: map[string]dockerNetwork{"app": {IPAddress: "172.24.1.3"}}}
	n := (&dockerAPI{}).describe(t.Context(), &i, scope, container{}, exitUnobserved).Node
	if !slices.Equal(n.Forwardable, []uint32{80}) || len(n.Published) != 0 {
		t.Fatalf("same project bridge: %v", n)
	}
	scope.networks = map[string]dockerNetwork{"separate": {IPAddress: "172.25.1.3"}}
	n = (&dockerAPI{}).describe(t.Context(), &i, scope, container{}, exitUnobserved).Node
	if len(n.Forwardable) != 0 || len(n.Published) != 0 {
		t.Fatalf("unreachable sibling: %v", n)
	}
}

func TestSiblingPortRejectsNonContainerAddresses(t *testing.T) {
	for _, addr := range []string{"", "127.0.0.1:22", "[::1]:22", "169.254.1.1:90", "host:1234", "172.24.5.6:0", "172.24.5.6:65536"} {
		if siblingPort(addr).Forward != nil {
			t.Errorf("accepted %q", addr)
		}
	}
}

func TestRootlessForwardRequiresVerifiedProcess(t *testing.T) {
	socket := testDockerSocket(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"Id":%q, "State":{"Status":"running","Pid":%d},"Config":{"ExposedPorts":{"8080/tcp":{}}},"NetworkSettings":{"Networks":{"app":{"IPAddress":"10.88.0.5"}}}}`, strings.Repeat("f", 64), os.Getpid())
	})
	d := newDockerAPI(socket)
	defer d.client.CloseIdleConnections()
	var i dockerInspect
	if err := d.get(t.Context(), "/containers/inspect/json", &i); err != nil {
		t.Fatal(err)
	}
	scope := dockerScope{rootless: true}
	if i.forwardHost(scope) != "" {
		t.Fatal("offered an unreachable bridge port without nsenter")
	}
	scope.nsenter = "/unused"
	c := d.describe(t.Context(), &i, scope, container{}, exitUnobserved)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if c.Target.Forward == nil {
		t.Fatal("missing handler")
	}
	if err := c.Target.Forward(ctx, 8080, func(uint32) { t.Error("opened a listener for an unrelated PID"); cancel() }); err == nil {
		t.Error("accepted a recycled PID")
	}
}
