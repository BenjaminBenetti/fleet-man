package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralmcp"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// fakeDaemon is the little of fleetd these tests need, on the local socket.
type fakeDaemon struct {
	fleetgrpc.UnimplementedFleetServiceServer

	mu       sync.Mutex
	state    *fleetgrpc.State
	config   *fleetgrpc.Config
	conflict func(*fleetgrpc.State) // runs once, before a settings write is compared
	events   chan *fleetgrpc.Event
	nudges   int
	writes   int // settings writes taken
	// exec answers Exec: what the command prints and its exit code.
	exec            func(argv []string) (string, int)
	execStream      func(*fleetgrpc.ExecStart, grpc.BidiStreamingServer[fleetgrpc.ExecIn, fleetgrpc.ExecOut]) error
	resolveQuestion func(*fleetgrpc.ResolveWorkflowQuestionRequest) *fleetgrpc.ResolveWorkflowQuestionReply
	// resolveExec answers ResolveExecCommand and saveLayout takes
	// SetGroupLayout. Only a demo sets them; without them the daemon does not
	// implement those, as the generated default does.
	resolveExec func(*fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error)
	saveLayout  func(*fleetgrpc.SetGroupLayoutRequest)
}

func (d *fakeDaemon) ResolveExecCommand(ctx context.Context, req *fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
	d.mu.Lock()
	resolve := d.resolveExec
	d.mu.Unlock()
	if resolve == nil {
		return d.UnimplementedFleetServiceServer.ResolveExecCommand(ctx, req)
	}
	return resolve(req)
}

func (d *fakeDaemon) SetGroupLayout(ctx context.Context, req *fleetgrpc.SetGroupLayoutRequest) (*fleetgrpc.MutationReply, error) {
	d.mu.Lock()
	save := d.saveLayout
	d.mu.Unlock()
	if save == nil {
		return d.UnimplementedFleetServiceServer.SetGroupLayout(ctx, req)
	}
	save(req)
	return &fleetgrpc.MutationReply{}, nil
}

// The fake runs nothing of this machine's, and keeps no layout, unless a demo
// asks it to.
func TestFakeDaemonResolvesNoCommandUnlessADemoAsks(t *testing.T) {
	startDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := fleetclient.DialLocal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Service().ResolveExecCommand(ctx, &fleetgrpc.ResolveExecCommandRequest{Fleet: "alpha", Instance: "box", Argv: []string{"sh", "-c", "true"}, Attach: true})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("ResolveExecCommand: %v, want Unimplemented", err)
	}
	_, err = conn.Service().SetGroupLayout(ctx, &fleetgrpc.SetGroupLayoutRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("SetGroupLayout: %v, want Unimplemented", err)
	}
}

func (d *fakeDaemon) Hello(context.Context, *fleetgrpc.HelloRequest) (*fleetgrpc.HelloReply, error) {
	// A start after the test binary's build is not stale to the client.
	return &fleetgrpc.HelloReply{ServerVersion: version.Version, StartedAt: timestamppb.Now()}, nil
}

func (d *fakeDaemon) GetState(context.Context, *fleetgrpc.GetStateRequest) (*fleetgrpc.GetStateReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &fleetgrpc.GetStateReply{State: proto.CloneOf(d.state)}, nil
}

func (d *fakeDaemon) GetConfig(context.Context, *fleetgrpc.GetConfigRequest) (*fleetgrpc.GetConfigReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &fleetgrpc.GetConfigReply{Config: proto.CloneOf(d.config)}, nil
}

func (d *fakeDaemon) SetConfig(_ context.Context, r *fleetgrpc.SetConfigRequest) (*fleetgrpc.SetConfigReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.config = r.GetConfig()
	return &fleetgrpc.SetConfigReply{Config: proto.CloneOf(d.config)}, nil
}

func (d *fakeDaemon) SetFleetSettings(_ context.Context, r *fleetgrpc.SetFleetSettingsRequest) (*fleetgrpc.MutationReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if fn := d.conflict; fn != nil {
		d.conflict = nil
		fn(d.state)
	}
	f := d.state.GetFleets()[r.GetFleet()]
	if !proto.Equal(f.GetSettings(), r.GetExpectedSettings()) {
		return nil, status.Error(codes.Aborted, "the settings changed")
	}
	f.Settings = r.GetSettings()
	d.writes++
	return &fleetgrpc.MutationReply{State: proto.CloneOf(d.state)}, nil
}

func (d *fakeDaemon) FleetTUIConnected(context.Context, *fleetgrpc.FleetTUIConnectedRequest) (*fleetgrpc.FleetTUIConnectedReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nudges++
	return &fleetgrpc.FleetTUIConnectedReply{}, nil
}

func (d *fakeDaemon) Watch(_ *fleetgrpc.WatchRequest, s grpc.ServerStreamingServer[fleetgrpc.Event]) error {
	d.mu.Lock()
	st := proto.CloneOf(d.state)
	d.mu.Unlock()
	if err := s.Send(&fleetgrpc.Event{Kind: &fleetgrpc.Event_StateChanged{StateChanged: &fleetgrpc.StateChanged{State: st}}}); err != nil {
		return err
	}
	for {
		select {
		case ev := <-d.events:
			if err := s.Send(ev); err != nil {
				return err
			}
		case <-s.Context().Done():
			return nil
		}
	}
}

// startDaemon serves a fake daemon on an isolated HOME's socket.
func startDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	home, err := os.MkdirTemp("", "fg") // t.TempDir can be too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	for _, name := range []string{fleetclient.EnvGateway, fleetclient.EnvSSH, fleetclient.EnvServer, fleetclient.EnvToken, fleetclient.EnvTUIProvidesAgent} {
		t.Setenv(name, "")
	}
	if err := os.MkdirAll(filepath.Join(home, ".fleet"), 0o700); err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("unix", filepath.Join(home, ".fleet", "fleet.sock"))
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDaemon{
		state: &fleetgrpc.State{Fleets: map[string]*fleetgrpc.Fleet{
			"alpha": {Name: "alpha", Settings: &fleetgrpc.FleetSettings{ClaudeCodeMount: true}},
		}},
		config: &fleetgrpc.Config{Mic: &fleetgrpc.MicSettings{}},
		events: make(chan *fleetgrpc.Event, 8),
	}
	gs := grpc.NewServer()
	fleetgrpc.RegisterFleetServiceServer(gs, d)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return d
}

// startBridge runs a bridge's Watch link and its WebSocket, without the
// services that write to the user's home or reach the network.
func startBridge(t *testing.T) (*Bridge, string) {
	t.Helper()
	b, err := New(Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(b.routes())
	b.link.start()
	t.Cleanup(func() {
		b.Close()
		srv.Close()
	})
	return b, srv.URL
}

// Close must keep the logger alive until even an in-flight reload has returned.
func TestCloseWaitsForConfigReload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(fleetclient.EnvGateway, "invalid://fixture")
	t.Setenv(fleetclient.EnvToken, "fixture")
	synctest.Test(t, func(t *testing.T) {
		logging, release := make(chan struct{}), make(chan struct{})
		b, err := New(Options{Logf: func(format string, args ...any) {
			t.Logf(format, args...)
			close(logging)
			<-release
		}})
		if err != nil {
			t.Fatal(err)
		}
		b.svc.connected(b.link.generation())
		<-logging
		closed := make(chan struct{})
		go func() { b.Close(); close(closed) }()
		<-b.svc.ctx.Done()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("Close returned while the reload was still logging")
		default:
		}
		// A Watch notification already on its way must not reset the
		// revision or start a new reload after shutdown began.
		b.svc.outputRev = 7
		b.svc.connected(b.link.generation())
		if b.svc.outputRev != 7 {
			t.Error("late connection admitted during shutdown")
		}
		close(release)
		<-closed
		b.Close()
	})
}

// client is a renderer stand-in.
type client struct {
	t  *testing.T
	ws *websocket.Conn
	id uint32
}

func dial(t *testing.T, b *Bridge, url string) *client {
	t.Helper()
	ws, resp, err := websocket.DefaultDialer.Dial(strings.Replace(url, "http", "ws", 1)+"/ws?token="+b.Token(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	t.Cleanup(func() { _ = ws.Close() })
	return &client{t: t, ws: ws}
}

func (c *client) read() serverFrame {
	c.t.Helper()
	_ = c.ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var f serverFrame
	if err := c.ws.ReadJSON(&f); err != nil {
		c.t.Fatalf("read: %v", err)
	}
	return f
}

// push reads until the named push for which ok holds.
func (c *client) push(name string, ok func(json.RawMessage) bool) json.RawMessage {
	c.t.Helper()
	var conn json.RawMessage
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		f := c.read()
		if f.Push == name && (ok == nil || ok(f.Data)) {
			return f.Data
		}
		if f.Push == "conn" {
			conn = f.Data
		}
	}
	c.t.Fatalf("no %s push; the connection is %s", name, conn)
	return nil
}

func (c *client) send(v any) {
	c.t.Helper()
	if err := c.ws.WriteJSON(v); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) start(method string, params any) uint32 {
	c.t.Helper()
	c.id++
	c.send(map[string]any{"id": c.id, "m": method, "p": params})
	return c.id
}

// reply reads call id's next frame.
func (c *client) reply(id uint32) serverFrame {
	c.t.Helper()
	for {
		if f := c.read(); f.ID == id {
			return f
		}
	}
}

func (c *client) call(method string, params any) (json.RawMessage, *WireError) {
	c.t.Helper()
	f := c.reply(c.start(method, params))
	return f.Result, f.Error
}

func TestTokenGuardsTheBridge(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	for _, token := range []string{"", "wrong", b.Token() + "x"} {
		resp, err := http.Get(url + "/ws?token=" + token)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("token %q: %s", token, resp.Status)
		}
		resp, err = http.Post(url+"/focus?token="+token, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("focus with token %q: %s", token, resp.Status)
		}
	}
}

func TestYapManStatus(t *testing.T) {
	startDaemon(t)
	t.Setenv("XDG_DATA_HOME", "")
	b, url := startBridge(t)
	c := dial(t, b, url)
	const token = "private-test-token"
	check := func(want string) {
		t.Helper()
		body, werr := c.call("mcp.yapManStatus", nil)
		var st admiralmcp.YapManStatus
		if werr != nil || json.Unmarshal(body, &st) != nil || st.State != want {
			t.Errorf("status = %q (%v), want %q", st.State, werr, want)
		}
		if strings.Contains(string(body), token) {
			t.Fatal("status exposed the MCP token")
		}
	}
	check("not detected")
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, "yap", "mcp"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"mcp.port": "6012", "mcp.token": token} {
		if err := os.WriteFile(filepath.Join(home, ".fleet", name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := admiralskill.EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	check("not connected")
	if err := admiralmcp.EnsureInstalled(); err != nil {
		t.Fatal(err)
	}
	check("connected")
}

func TestFocus(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	raised := 0
	b.opts.Focus = func() { raised++ }
	resp, err := http.Post(url+"/focus?token="+b.Token(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || raised != 1 {
		t.Fatalf("%s, raised %d times", resp.Status, raised)
	}
}

// Every renderer, also one that connects later, gets the connection and the
// state, then ready.
func TestRendererGetsTheState(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	hasAlpha := func(d json.RawMessage) bool { return strings.Contains(string(d), `"alpha"`) }
	dial(t, b, url).push("stateChanged", hasAlpha)

	late := dial(t, b, url)
	var seen []string
	for {
		f := late.read()
		seen = append(seen, f.Push)
		if f.Push == "ready" {
			break
		}
	}
	if got := strings.Join(seen, " "); !strings.Contains(got, "conn") || !strings.Contains(got, "stateChanged") {
		t.Fatalf("replayed %q", got)
	}
}

// Runtime pushes are deltas; a later renderer gets their merge.
func TestRuntimeSnapshotMergesDeltas(t *testing.T) {
	d := startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	for _, name := range []string{"one", "two"} {
		d.events <- &fleetgrpc.Event{Kind: &fleetgrpc.Event_RuntimeChanged{RuntimeChanged: &fleetgrpc.RuntimeChanged{
			Runtime: []*fleetgrpc.InstanceRuntime{{Fleet: "alpha", Instance: name}},
		}}}
		got := c.push("runtimeChanged", nil)
		if !strings.Contains(string(got), name) || (name == "two" && strings.Contains(string(got), `"one"`)) {
			t.Fatalf("delta for %s: %s", name, got)
		}
	}
	late := dial(t, b, url).push("runtimeSnapshot", nil)
	for _, name := range []string{"one", "two"} {
		if !strings.Contains(string(late), `"`+name+`"`) {
			t.Errorf("snapshot misses %s: %s", name, late)
		}
	}
}

// The workflow notifications reach every renderer, a later one too.
func TestWorkflowNotificationsReachRenderers(t *testing.T) {
	d := startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	d.events <- &fleetgrpc.Event{Kind: &fleetgrpc.Event_WorkflowNotifications{WorkflowNotifications: &fleetgrpc.WorkflowNotifications{
		Notifications: []*fleetgrpc.WorkflowNotification{{Id: "r1/tell/1", Fleet: "alpha", Workflow: "triage", RunId: "r1", Stage: "tell", Round: 1, Message: "PR 7 needs you"}},
	}}}
	for _, got := range [][]byte{c.push("workflowNotifications", nil), dial(t, b, url).push("workflowNotifications", nil)} {
		if !strings.Contains(string(got), `"runId":"r1"`) || !strings.Contains(string(got), "PR 7 needs you") {
			t.Fatalf("pushed %s", got)
		}
	}
}

func TestRPCRelay(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	res, werr := c.call("rpc", map[string]any{"method": "GetState", "request": map[string]any{}})
	if werr != nil || !strings.Contains(string(res), `"claudeCodeMount":true`) {
		t.Fatalf("GetState = %s, %v", res, werr)
	}
	for _, tc := range []struct {
		method string
		params any
		code   string
		msg    string
	}{
		{"rpc", map[string]any{"method": "NoSuch"}, "Unknown", "no such RPC"},
		{"rpc", map[string]any{"method": "Watch"}, "Unknown", "cannot be called this way"},
		{"rpcStream", map[string]any{"method": "GetState"}, "Unknown", "cannot be called this way"},
		{"rpcStream", map[string]any{"method": "Exec"}, "Unknown", "cannot be called this way"},
		{"rpc", map[string]any{"method": "GetState", "request": 7}, "Unknown", "bad GetState request"},
		{"rpc", map[string]any{"method": "RemoveKubeCluster", "request": map[string]any{}}, "Unimplemented", "RemoveKubeCluster"},
		{"nope", nil, "Unimplemented", "unknown method"},
	} {
		_, werr := c.call(tc.method, tc.params)
		if werr == nil || werr.Code != tc.code || !strings.Contains(werr.Message, tc.msg) || strings.Contains(werr.Message, "rpc error") {
			t.Errorf("%s %v: %+v", tc.method, tc.params, werr)
		}
	}
}

// The bridge can rebind before the renderer receives the connection push.
// The new daemon has the same fleet and instance names and no Application
// methods: Unimplemented means the stale request reached that daemon.
func TestApplicationTarget(t *testing.T) {
	d := startDaemon(t)
	d.state.Fleets["alpha"].Instances = []*fleetgrpc.Instance{{
		Name: "box", ContainerId: proto.String("current"), Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING,
	}}
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", nil)
	old := b.link.generation()
	b.link.rebind()
	c.push("stateChanged", nil)
	for _, tc := range []struct {
		gen       int
		container string
		want      string
	}{
		{old, "current", "Aborted"},
		{b.link.generation(), "replaced", "Aborted"},
		{b.link.generation(), "current", "Unimplemented"},
	} {
		target := map[string]any{"gen": tc.gen, "containerId": tc.container}
		_, err := c.call("browser.open", map[string]any{
			"fleet": "alpha", "instance": "box", "targetPort": 8080, "target": target,
		})
		if err == nil || err.Code != tc.want {
			t.Errorf("browser.open with %v: got %v, want %s", target, err, tc.want)
		}
		_, err = c.call("pty.attach", map[string]any{
			"fleet": "alpha", "instance": "box", "target": target, "command": []string{"sh"},
		})
		if err == nil || err.Code != tc.want {
			t.Errorf("Application shell with %v: got %v, want %s", target, err, tc.want)
		}
		for _, method := range []string{"ApplicationAction", "SetApplicationTelemetry", "QueryApplicationTelemetry", "WatchApplication", "ApplicationLogs", "ApplicationForward"} {
			relay := "rpc"
			if method == "WatchApplication" || method == "ApplicationLogs" || method == "ApplicationForward" {
				relay = "rpcStream"
			}
			_, err := c.call(relay, map[string]any{
				"method": method, "target": target, "request": instanceRef{Fleet: "alpha", Instance: "box"},
			})
			if err == nil || err.Code != tc.want {
				t.Errorf("%s with %v: got %v, want %s", method, target, err, tc.want)
			}
		}
	}
}

func TestApplicationShellTarget(t *testing.T) {
	d := startDaemon(t)
	d.state.Fleets["alpha"].Instances = []*fleetgrpc.Instance{{
		Name: "box", ContainerId: proto.String("original"), Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING,
	}}
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", nil)
	attach := func(endpoint string) {
		t.Helper()
		_, err := c.call("pty.attach", map[string]any{
			"fleet": "alpha", "instance": "box", "command": []string{"sh"},
			"target": map[string]any{"endpoint": endpoint, "gen": b.link.generation(), "containerId": "original"},
		})
		if err == nil || err.Code != "Aborted" {
			t.Fatalf("saved Application shell on %q: got %v, want Aborted", endpoint, err)
		}
	}
	// A saved layout carries its original endpoint even after a restart
	// gives both connections the same generation number.
	attach("another-endpoint")
	d.mu.Lock()
	d.resolveExec = func(*fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
		// The new instance snapshot overtakes the command reply.
		b.link.mu.Lock()
		defer b.link.mu.Unlock()
		next := proto.Clone(b.link.state).(*fleetgrpc.State)
		next.Fleets["alpha"].Instances[0].ContainerId = proto.String("replacement")
		b.link.state = next
		return &fleetgrpc.ResolveExecCommandReply{}, nil
	}
	d.mu.Unlock()
	attach(endpointKey())
}

func TestRPCStreamEndsWhenCancelled(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	id := c.start("rpcStream", map[string]any{"method": "Watch", "request": map[string]any{}})
	if f := c.reply(id); !strings.Contains(string(f.Event), "stateChanged") {
		t.Fatalf("first frame %+v", f)
	}
	c.send(map[string]any{"id": id, "cancel": true})
	if f := c.reply(id); f.Error == nil && !f.End {
		t.Fatalf("after cancel: %+v", f)
	}
}

// A panicking method is that call's error, not the end of the GUI.
func TestPanicIsTheCallsError(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	b.on("boom", func(*Call, json.RawMessage) (any, error) { panic("boom") })
	c := dial(t, b, url)
	if _, werr := c.call("boom", nil); werr == nil || !strings.Contains(werr.Message, "internal error: boom") {
		t.Fatalf("%+v", werr)
	}
	if _, werr := c.call("rpc", map[string]any{"method": "GetState"}); werr != nil {
		t.Fatalf("after the panic: %+v", werr)
	}
}

// A settings patch changes only what it names, on top of what another client
// wrote meanwhile.
func TestSettingsPatchKeepsConcurrentChanges(t *testing.T) {
	d := startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	d.mu.Lock()
	d.conflict = func(st *fleetgrpc.State) { st.Fleets["alpha"].Settings.GhMount = true }
	d.mu.Unlock()
	if _, werr := c.call("settings.patch", map[string]any{"fleet": "alpha", "patch": map[string]any{"codexMount": true}}); werr != nil {
		t.Fatal(werr)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	got := d.state.Fleets["alpha"].Settings
	if !got.GetClaudeCodeMount() || !got.GetGhMount() || !got.GetCodexMount() {
		t.Fatalf("settings = %v", got)
	}
}

func TestItemPatchKeepsConcurrentChanges(t *testing.T) {
	d := startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	save := func(params map[string]any) *WireError {
		params["fleet"] = "alpha"
		_, werr := c.call("agent.save", params)
		return werr
	}
	if werr := save(map[string]any{"item": map[string]any{"name": "a", "command": "run"}}); werr != nil {
		t.Fatal(werr)
	}
	// Another client edits the same agent meanwhile.
	d.mu.Lock()
	d.conflict = func(st *fleetgrpc.State) { st.Fleets["alpha"].Settings.Agents[0].SystemPrompt = "theirs" }
	d.mu.Unlock()
	if werr := save(map[string]any{"name": "a", "patch": map[string]any{"name": "b", "command": "mine"}}); werr != nil {
		t.Fatal(werr)
	}
	d.mu.Lock()
	got := d.state.Fleets["alpha"].Settings.Agents[0]
	d.mu.Unlock()
	if got.Name != "b" || got.Command != "mine" || got.SystemPrompt != "theirs" {
		t.Fatalf("got %v", got)
	}
	if werr := save(map[string]any{"name": "a", "patch": map[string]any{"command": "x"}}); werr == nil {
		t.Fatal("patched an agent that is gone")
	}
	if werr := save(map[string]any{"gen": b.link.generation() + 1, "name": "b", "patch": map[string]any{"command": "x"}}); werr == nil {
		t.Fatal("saved over a switch")
	}
}

func TestConfigPatch(t *testing.T) {
	d := startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	if _, werr := c.call("config.patch", map[string]any{"mic": map[string]any{"enabled": true}}); werr != nil {
		t.Fatal(werr)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.config.GetMic().GetEnabled() {
		t.Fatalf("config = %v", d.config)
	}
}

func TestMergePatch(t *testing.T) {
	base := func() *fleetgrpc.FleetSettings {
		return &fleetgrpc.FleetSettings{ClaudeCodeMount: true, CustomMounts: []string{"/a"}}
	}
	for _, tc := range []struct{ name, patch, want string }{
		{"sets", `{"ghMount":true}`, "gh claude 1"},
		{"clears with null", `{"claudeCodeMount":null}`, "1"},
		{"clears with the zero value", `{"claudeCodeMount":false}`, "1"},
		{"replaces a list", `{"customMounts":[]}`, "claude 0"},
		{"touches nothing else", `{}`, "claude 1"},
	} {
		s := base()
		if err := mergePatch(s.ProtoReflect(), json.RawMessage(tc.patch)); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var got []string
		if s.GetGhMount() {
			got = append(got, "gh")
		}
		if s.GetClaudeCodeMount() {
			got = append(got, "claude")
		}
		got = append(got, fmt.Sprint(len(s.GetCustomMounts())))
		if g := strings.Join(got, " "); g != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, g, tc.want)
		}
	}
	for _, bad := range []string{`[]`, `{"nope":1}`, `{"ghMount":"x"}`} {
		if err := mergePatch(base().ProtoReflect(), json.RawMessage(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestWireError(t *testing.T) {
	st := status.New(codes.NotFound, "no such fleet")
	if got := toWireError(st.Err()); got.Code != "NotFound" || got.Message != "no such fleet" {
		t.Errorf("%+v", got)
	}
	if got := toWireError(errors.New("plain")); got.Code != "Unknown" || got.Message != "plain" {
		t.Errorf("%+v", got)
	}
	with, err := st.WithDetails(&fleetgrpc.UnknownSSHHostKey{Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	got := toWireError(with.Err())
	if len(got.Details) != 1 || !strings.Contains(string(got.Details[0]), `"UnknownSSHHostKey"`) {
		t.Errorf("details %s", got.Details)
	}
}

func TestPrefs(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	set := func(v map[string]any) {
		t.Helper()
		if _, werr := c.call("prefs.set", v); werr != nil {
			t.Fatal(werr)
		}
	}
	set(map[string]any{"theme": "nord", "dock": map[string]any{"a": 1}})
	set(map[string]any{"theme": nil})
	got, err := b.svc.prefs.load()
	if err != nil || len(got) != 1 || !json.Valid(got["dock"]) {
		t.Fatalf("%v, %v", got, err)
	}
	if err := os.WriteFile(prefsPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := b.svc.prefs.load(); err != nil || len(got) != 0 {
		t.Fatalf("a broken file: %v, %v", got, err)
	}
}

// Copies that touch this machine wait for the user. Allowing copies for the
// session never allows opening files, and both stop at the instance.
func TestDelegatedCopiesAsk(t *testing.T) {
	startDaemon(t)
	b, _ := startBridge(t)
	k := b.svc.copies
	ask := func(instance string, open bool) int {
		t.Helper()
		k.request(&fleetgrpc.FileCopy{Fleet: "alpha", Instance: instance, Src: "/w/x", Dst: "local:", Open: open})
		k.mu.Lock()
		defer k.mu.Unlock()
		return len(k.pending)
	}
	decide := func(answer string) {
		t.Helper()
		k.mu.Lock()
		id := k.pending[0].ID
		k.mu.Unlock()
		if err := k.decide(id, answer); err != nil {
			t.Fatal(err)
		}
		if err := k.decide(id, answer); err == nil {
			t.Fatal("answered twice")
		}
	}
	if ask("one", false) != 1 {
		t.Fatal("the first copy did not wait")
	}
	decide("session")
	if ask("one", false) != 0 {
		t.Fatal("an allowed instance's copy waited")
	}
	if ask("one", true) != 1 {
		t.Fatal("allowing copies allowed opening")
	}
	decide("deny")
	if ask("two", false) != 1 {
		t.Fatal("allowing one instance allowed another")
	}
	decide("once")
	if ask("two", false) != 1 {
		t.Fatal("allowing once lasted")
	}
}

// Every bridge method the renderer names exists.
func TestRendererMethodsExist(t *testing.T) {
	b, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	named := regexp.MustCompile(`\b(?:call|stream|open)(?:<[^()]*>)?\(\s*"([a-z][A-Za-z]*(?:\.[A-Za-z]+)+)"`)
	found := 0
	err = filepath.WalkDir("../../../gui/src", func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(strings.TrimSuffix(path, "x"), ".ts") {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range named.FindAllSubmatch(body, -1) {
			found++
			if _, ok := b.methods[string(m[1])]; !ok {
				t.Errorf("%s calls %s, which the bridge does not have", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 40 {
		t.Fatalf("found only %d calls: the pattern no longer fits the renderer", found)
	}
}
