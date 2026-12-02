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

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// The editor demo serves the built renderer to a browser, talking to this
// package's bridge over a fake daemon with made-up state: no fleetd, no
// instances, no agents run. It is for driving the real editor by hand or from
// a browser script, and is skipped unless asked for:
//
//	FLEET_GUI_DEMO       a folder to talk through: the page's address is
//	                     written to url, and the demo ends when done appears;
//	                     then saved.json holds the fleet's saved workflows
//	FLEET_GUI_DEMO_APP   the built renderer (gui/dist/renderer)
//	FLEET_GUI_DEMO_RUNS  optional: run snapshots (GetWorkflowRun JSON) to serve
//	FLEET_GUI_DEMO_WORKFLOWS optional: workflows the fleet starts with, as
//	                     saved.json has them
//	FLEET_GUI_DEMO_PORT  optional: the page's port on 127.0.0.1
const (
	envDemo          = "FLEET_GUI_DEMO"
	envDemoApp       = "FLEET_GUI_DEMO_APP"
	envDemoRuns      = "FLEET_GUI_DEMO_RUNS"
	envDemoWorkflows = "FLEET_GUI_DEMO_WORKFLOWS"
	envDemoPort      = "FLEET_GUI_DEMO_PORT"
)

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
		}
		if json.Unmarshal(b, &r) != nil || (req.GetFleet() != "" && r.Fleet != req.GetFleet()) || (req.GetWorkflow() != "" && r.Workflow != req.GetWorkflow()) {
			continue
		}
		out.Runs = append(out.Runs, &fleetgrpc.WorkflowRunSummary{RunId: r.ID, Fleet: r.Fleet, Workflow: r.Workflow, Status: r.Status, Started: r.Started, Finished: r.Finished, Failure: r.Failure})
	}
	slices.SortFunc(out.Runs, func(a, b *fleetgrpc.WorkflowRunSummary) int { return strings.Compare(b.GetStarted(), a.GetStarted()) })
	return out, nil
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
	d.mu.Unlock()
	if path := os.Getenv(envDemoWorkflows); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var raw []json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		for _, r := range raw {
			var w fleetgrpc.Workflow
			if err := protojson.Unmarshal(r, &w); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			d.state.Fleets["alpha"].Settings.Workflows = append(d.state.Fleets["alpha"].Settings.Workflows, &w)
			d.mu.Unlock()
		}
	}
	b, bridgeURL := startBridge(t)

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
	saved := d.state.Fleets["alpha"].GetSettings().GetWorkflows()
	d.mu.Unlock()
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
