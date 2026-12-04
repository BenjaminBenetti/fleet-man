package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
)

// The editor demo serves the built renderer to a browser, talking to this
// package's bridge over a fake daemon with made-up state: no fleetd, no
// instances, no agents run. It is for driving the real editor by hand or from
// a browser script, and is skipped unless asked for:
//
//	FLEET_GUI_DEMO       a folder to talk through: the page's address is
//	                     written to url, and the demo ends when done appears;
//	                     a notify.json written there (a protojson
//	                     WorkflowNotification) is pushed as a new one, as a
//	                     run's notify stage would, and removed;
//	                     then saved.json holds the fleet's saved workflows,
//	                     settings.json all its settings, as they started and
//	                     as they ended, and how many writes changed them
//	FLEET_GUI_DEMO_APP   the built renderer (gui/dist/renderer)
//	FLEET_GUI_DEMO_RUNS  optional: run snapshots (GetWorkflowRun JSON) to serve;
//	                     their notifications are the latest ones at the start
//	FLEET_GUI_DEMO_WORKFLOWS optional: workflows the fleet starts with, as
//	                     saved.json has them
//	FLEET_GUI_DEMO_TRIGGERS optional: triggers the fleet starts with, a JSON
//	                     list of protojson Triggers
//	FLEET_GUI_DEMO_PORT  optional: the page's port on 127.0.0.1
//	FLEET_GUI_DEMO_PLUGINS optional: when set, the GUI's plugins are built and
//	                     its plugin registries looked at, as in the app (the
//	                     renderer cannot load a plugin's bundle in a browser)
const (
	envDemo          = "FLEET_GUI_DEMO"
	envDemoApp       = "FLEET_GUI_DEMO_APP"
	envDemoRuns      = "FLEET_GUI_DEMO_RUNS"
	envDemoWorkflows = "FLEET_GUI_DEMO_WORKFLOWS"
	envDemoTriggers  = "FLEET_GUI_DEMO_TRIGGERS"
	envDemoPort      = "FLEET_GUI_DEMO_PORT"
	envDemoPlugins   = "FLEET_GUI_DEMO_PLUGINS"
)

// ListDeployTargets offers the demo's agents a devcontainer, by default, or
// Coder: no machine is asked.
func (d *fakeDaemon) ListDeployTargets(context.Context, *fleetgrpc.ListDeployTargetsRequest) (*fleetgrpc.ListDeployTargetsReply, error) {
	dev := &fleetgrpc.DeployTarget{Backend: fleetgrpc.BackendType_BACKEND_TYPE_DEVCONTAINER}
	return &fleetgrpc.ListDeployTargetsReply{
		Targets:       []*fleetgrpc.DeployTargetOption{{Target: dev, Available: true}, {Target: &fleetgrpc.DeployTarget{Backend: fleetgrpc.BackendType_BACKEND_TYPE_CODER}, Available: true}},
		DefaultTarget: dev,
	}, nil
}

// readDemoList reads a JSON list of protojson messages from the file an
// environment variable names, if it names one.
func readDemoList[M proto.Message](t *testing.T, env string, newMsg func() M) []M {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	out := make([]M, 0, len(raw))
	for _, r := range raw {
		m := newMsg()
		if err := protojson.Unmarshal(r, m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// demoRuns are the runs the fake daemon serves, by id.
var demoRuns = map[string][]byte{}

func (d *fakeDaemon) GetWorkflowRun(req *fleetgrpc.GetWorkflowRunRequest, s grpc.ServerStreamingServer[fleetgrpc.GetWorkflowRunReply]) error {
	b, ok := demoRuns[req.GetRunId()]
	if !ok {
		return status.Error(codes.NotFound, "workflow run not found")
	}
	return s.Send(&fleetgrpc.GetWorkflowRunReply{RunJson: b})
}

func (d *fakeDaemon) ListWorkflowRuns(_ context.Context, req *fleetgrpc.ListWorkflowRunsRequest) (*fleetgrpc.ListWorkflowRunsReply, error) {
	out := &fleetgrpc.ListWorkflowRunsReply{}
	for _, b := range demoRuns {
		var r struct {
			ID, Fleet, Workflow, Status, Started, Finished, Failure string
			Notifications                                           []json.RawMessage
			Visits                                                  []struct{ Waiting, Finished string }
		}
		if json.Unmarshal(b, &r) != nil || (req.GetFleet() != "" && r.Fleet != req.GetFleet()) || (req.GetWorkflow() != "" && r.Workflow != req.GetWorkflow()) {
			continue
		}
		sum := &fleetgrpc.WorkflowRunSummary{RunId: r.ID, Fleet: r.Fleet, Workflow: r.Workflow, Status: r.Status, Started: r.Started, Finished: r.Finished, Failure: r.Failure, Notifications: int32(len(r.Notifications))}
		for _, v := range r.Visits {
			if v.Finished == "" && strings.HasPrefix(v.Waiting, "waiting for memory") {
				sum.Waiting = v.Waiting
				break
			}
		}
		out.Runs = append(out.Runs, sum)
	}
	slices.SortFunc(out.Runs, func(a, b *fleetgrpc.WorkflowRunSummary) int { return strings.Compare(b.GetStarted(), a.GetStarted()) })
	return out, nil
}

// demoNotes are the notifications in the demo runs, newest first, as the
// daemon tells of them.
func demoNotes() []*fleetgrpc.WorkflowNotification {
	var out []*fleetgrpc.WorkflowNotification
	for _, b := range demoRuns {
		var r struct {
			ID, Fleet, Workflow string
			Notifications       []struct {
				Stage, Message, At string
				Round              int32
			}
		}
		if json.Unmarshal(b, &r) != nil {
			continue
		}
		for _, n := range r.Notifications {
			out = append(out, &fleetgrpc.WorkflowNotification{Id: fmt.Sprintf("%s/%s/%d", r.ID, n.Stage, n.Round), Fleet: r.Fleet, Workflow: r.Workflow, RunId: r.ID, Stage: n.Stage, Round: n.Round, Message: n.Message, At: n.At})
		}
	}
	slices.SortFunc(out, func(a, b *fleetgrpc.WorkflowNotification) int { return strings.Compare(b.GetAt(), a.GetAt()) })
	return out
}

// pushDemoNotes tells the renderers of the demo's notifications, then of each
// notify.json written to dir, until ctx ends.
func (d *fakeDaemon) pushDemoNotes(ctx context.Context, dir string) {
	notes := demoNotes()
	push := func() {
		ev := &fleetgrpc.Event{Kind: &fleetgrpc.Event_WorkflowNotifications{WorkflowNotifications: &fleetgrpc.WorkflowNotifications{Notifications: slices.Clone(notes)}}}
		select {
		case d.events <- ev:
		case <-ctx.Done():
		}
	}
	push()
	next := filepath.Join(dir, "notify.json")
	for ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		b, err := os.ReadFile(next)
		if err != nil {
			continue
		}
		_ = os.Remove(next)
		n := &fleetgrpc.WorkflowNotification{}
		if protojson.Unmarshal(b, n) != nil {
			continue
		}
		notes = append([]*fleetgrpc.WorkflowNotification{n}, notes...)
		push()
	}
}

// hostShim stands in for the Electron preload: the bridge's address and
// nothing that touches the machine.
const hostShim = `<script>
window.fleetHost = {
  init: { ws: %q, platform: "linux", nativeFrame: true, home: "/home/demo", electron: "demo" },
  window: async () => undefined, onWindowState: () => () => {}, zoom: async () => {}, theme: async () => {},
  openExternal: async () => {}, showItem: async () => {}, writeClipboard: async () => {}, readClipboard: async () => "",
  clipboardImages: async () => [], saveTemp: async () => "", removeTemp: async () => {}, pick: async () => [],
  savePath: async () => "", saveText: async () => "", openText: async () => undefined, pathForFile: () => "",
  capture: async () => "", openFolder: async () => {},
};
</script>`

func TestEditorDemo(t *testing.T) {
	dir, app := os.Getenv(envDemo), os.Getenv(envDemoApp)
	if dir == "" || app == "" {
		t.Skipf("set %s and %s to serve the editor demo", envDemo, envDemoApp)
	}
	index, err := os.ReadFile(filepath.Join(app, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if runs := os.Getenv(envDemoRuns); runs != "" {
		files, _ := filepath.Glob(filepath.Join(runs, "*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var r struct{ ID string }
			if err := json.Unmarshal(b, &r); err != nil || r.ID == "" {
				t.Fatalf("%s: not a run: %v", f, err)
			}
			demoRuns[r.ID] = b
		}
		t.Cleanup(func() { clear(demoRuns) })
	}

	d := startDaemon(t)
	d.mu.Lock()
	d.state.Fleets["alpha"].Settings.Agents = []*fleetgrpc.Agent{
		{Name: "coordinator", SystemPrompt: "You coordinate home visits for a small repair business.", Command: "claude --dangerously-skip-permissions --append-system-prompt ${SYS_PROMPT} ${PROMPT}"},
		{Name: "notifier", SystemPrompt: "You write short messages to customers."},
	}
	d.state.Fleets["alpha"].Settings.Workflows = readDemoList(t, envDemoWorkflows, func() *fleetgrpc.Workflow { return &fleetgrpc.Workflow{} })
	d.state.Fleets["alpha"].Settings.Triggers = readDemoList(t, envDemoTriggers, func() *fleetgrpc.Trigger { return &fleetgrpc.Trigger{} })
	started := proto.CloneOf(d.state.Fleets["alpha"].GetSettings())
	d.mu.Unlock()
	b, bridgeURL := startBridge(t)
	notesCtx, stopNotes := context.WithCancel(context.Background())
	t.Cleanup(stopNotes)
	go d.pushDemoNotes(notesCtx, dir)
	if os.Getenv(envDemoPlugins) != "" {
		if err := plugins.InstallSDK(filepath.Dir(app)); err != nil {
			t.Fatal(err)
		}
		go b.svc.plugins.Run(notesCtx)
		go b.svc.registries.Run(notesCtx)
	}

	page := strings.Replace(string(index), "<script", fmt.Sprintf(hostShim, "ws"+strings.TrimPrefix(bridgeURL, "http")+"/ws?token="+url.QueryEscape(b.Token()))+"\n<script", 1)
	files := http.FileServer(http.Dir(app))
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
			return
		}
		files.ServeHTTP(w, r)
	})
	port := os.Getenv(envDemoPort)
	if port == "" {
		port = "0"
	}
	lis, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })

	addr := "http://" + lis.Addr().String() + "/"
	if err := os.WriteFile(filepath.Join(dir, "url"), []byte(addr), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("editor demo at %s", addr)
	done := filepath.Join(dir, "done")
	for end := time.Now().Add(15 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if _, err := os.Stat(done); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no done after 15 minutes")
		}
	}

	d.mu.Lock()
	ended := proto.CloneOf(d.state.Fleets["alpha"].GetSettings())
	writes := d.writes
	d.mu.Unlock()
	saved := ended.GetWorkflows()
	var all bytes.Buffer
	fmt.Fprintf(&all, "{\"writes\": %d,\n\"started\": ", writes)
	for i, s := range []*fleetgrpc.FleetSettings{started, ended} {
		if i > 0 {
			all.WriteString(",\n\"ended\": ")
		}
		j, err := protojson.MarshalOptions{Multiline: true}.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(j)
	}
	all.WriteString("}\n")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), all.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteString("[")
	for i, w := range saved {
		if i > 0 {
			out.WriteString(",")
		}
		j, err := protojson.MarshalOptions{Multiline: true}.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(j)
	}
	out.WriteString("]\n")
	if err := os.WriteFile(filepath.Join(dir, "saved.json"), out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
