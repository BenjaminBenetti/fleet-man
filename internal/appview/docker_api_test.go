package appview

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Exercise the real transport and event reader without using a Docker engine.
func testDockerSocket(t *testing.T, handle http.HandlerFunc) string {
	t.Helper()
	// A Unix socket path under t.TempDir can exceed macOS's limit.
	dir, err := os.MkdirTemp("/tmp", "avd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "d")
	s := httptest.NewUnstartedServer(handle)
	s.Listener.Close()
	s.Listener, err = net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s.Start()
	t.Cleanup(s.Close)
	return path
}

func testDockerWatch(t *testing.T, cfg Config) func() engineUpdate {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	updates := make(chan engineUpdate, 8)
	go func() {
		defer close(done)
		watchDocker(ctx, cfg, 20*time.Millisecond, func(u engineUpdate) {
			select {
			case updates <- u:
			case <-ctx.Done():
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("Docker watch failed to stop")
		}
	})
	return func() engineUpdate {
		t.Helper()
		select {
		case u := <-updates:
			return u
		case <-time.After(8 * time.Second):
			t.Fatal("Docker discovery stalled")
		}
		return engineUpdate{}
	}
}

func TestComposeStartChecksProjectAtClick(t *testing.T) {
	dir := t.TempDir()
	file := writeCompose(t, dir, "services: {db: {image: postgres}}")
	me := strings.Repeat("a", 64)
	var conflict atomic.Bool
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			fmt.Fprint(w, "OK")
		case "/info":
			fmt.Fprint(w, `{"ID":"engine"}`)
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Config":{"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/dev"}}}`, me)
		case "/events":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q,"Labels":{"com.docker.compose.project":"dev"}}`, me)
			if conflict.Load() {
				fmt.Fprintf(w, `,{"Id":%q,"Labels":{"com.docker.compose.project":"taken","com.docker.compose.project.working_dir":"/another"}}`, strings.Repeat("b", 64))
			}
			fmt.Fprint(w, "]")
		default:
			http.NotFound(w, r)
		}
	})
	// The effective name can come from .env. Only explicit actions
	// should run config. The map predates a second project's arrival.
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
case " $* " in
  *" config "*) echo '{"name":"taken"}' ;;
  *" up "*) echo "$@" >> launched ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_HOST", "unix://"+socket)
	t.Setenv("DOCKER_CONTEXT", "")
	e := testDockerWatch(t, Config{ContainerID: me, Workspace: dir})()
	if e.Engine != "shared" {
		t.Fatal("missing shared engine")
	}
	start := func(project, service, action string) error {
		return e.composeStart(dir, dir, project, []string{file}, service).Action(t.Context(), action)
	}
	conflict.Store(true)
	if start("", "", "start-file") == nil || start("taken", "db", "start") == nil || start("dev", "db", "start") == nil {
		t.Error("allowed up to replace another project's containers")
	}
	log := filepath.Join(dir, "launched")
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("ran compose up despite conflicting ownership")
	}
	conflict.Store(false)
	if err := start("", "", "start-file"); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(args), "unix://"+socket) || !strings.Contains(string(args), "--project-name taken") {
		t.Error("up did not use the selected engine and checked project")
	}
}

func TestDockerWatch(t *testing.T) {
	me, db, foreign := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	var stage, subscriptions, posts, tops atomic.Int32
	events := make(chan string, 8)
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		phase := stage.Load()
		q := r.URL.Query()
		switch r.URL.Path {
		case "/_ping":
			w.Header().Set("API-Version", "1.44")
			fmt.Fprint(w, "OK")
		case "/v1.44/info":
			fmt.Fprint(w, `{"ID":"test-engine"}`)
		case "/v1.44/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Config":{"Labels":{"com.docker.compose.project":"dev","com.docker.compose.service":"app","com.docker.compose.project.working_dir":"/workspace"}}}`, me)
		case "/v1.44/events":
			var f map[string][]string
			if json.Unmarshal([]byte(q.Get("filters")), &f) != nil || !slices.Equal(f["type"], []string{"container", "network"}) || !slices.Contains(f["event"], "health_status") || !slices.Contains(f["event"], "die") || slices.Contains(f["event"], "exec_create") {
				t.Errorf("event filter=%v", f)
			}
			subscriptions.Add(1)
			w.(http.Flusher).Flush()
			for {
				select {
				case ev := <-events:
					if ev == "" {
						return
					}
					fmt.Fprintf(w, "{\"Action\":%q,\"Actor\":{\"ID\":%q}}\n", ev, db)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		case "/v1.44/containers/json":
			if subscriptions.Load() == 0 || q.Get("all") != "1" {
				t.Error("must subscribe before listing all containers")
			}
			fmt.Fprintf(w, `[{"Id":%q},{"Id":%q},{"Id":"../invalid"}`, me, foreign)
			if phase != 4 {
				fmt.Fprintf(w, `,{"Id":%q,"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/workspace"}}`, db)
			}
			fmt.Fprint(w, "]")
		case "/v1.44/containers/" + db + "/json":
			state, exit := "running", 0
			if phase == 1 || phase == 3 {
				state, exit = "exited", 137 // only the first exit was requested through Docker
			}
			fmt.Fprintf(w, `{
				"Id":%q,"Name":"/dev-db-1","Path":"start.sh","Args":["--password","do-not-show"],
				"Config":{"Image":"custom/db:dev","Tty":%t,"Env":["PG_VERSION=16","POSTGRES_PASSWORD=do-not-show"],"Labels":{
					"com.docker.compose.project":"dev","com.docker.compose.service":"db","com.docker.compose.container-number":"1",
					"com.docker.compose.project.working_dir":"/workspace","com.docker.compose.project.config_files":"compose.yaml,/workspace/override.yml","com.docker.compose.depends_on":"cache:service_started:false"
				}},
				"State":{"Status":%q,"ExitCode":%d,"Error":"password=qa-state-marker","StartedAt":"2026-12-31T00:00:0%dZ","FinishedAt":"2026-12-31T00:00:05Z"}
			}`, db, phase == 1, state, exit, phase/2)
		case "/v1.44/containers/" + db + "/top":
			tops.Add(1)
			fmt.Fprint(w, `{"Titles":["PID","COMMAND"],"Processes":[["123","postgres -D /var/lib/data"]]}`)
		case "/v1.44/containers/" + db + "/logs":
			if q.Get("timestamps") != "true" || q.Get("tail") != "25" || q.Get("stdout") != "true" || q.Get("stderr") != "true" || q.Get("follow") != "false" {
				t.Errorf("logs query=%v", q)
			}
			line := "2026-12-30T23:59:59Z older\n2026-12-31T00:00:03Z warning password=qa-log-marker\n"
			if phase != 1 {
				header := []byte{1, 0, 0, 0, 0, 0, 0, 0}
				binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
				w.Write(header)
			}
			fmt.Fprint(w, line)
		case "/v1.44/containers/" + db + "/stop", "/v1.44/containers/" + db + "/restart", "/v1.44/containers/" + db + "/start":
			posts.Add(1)
			if r.Method != "POST" {
				t.Errorf("unexpected action method %q", r.Method)
			}
			if strings.HasSuffix(r.URL.Path, "/restart") {
				http.Error(w, "do-not-show", http.StatusInternalServerError)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	next := testDockerWatch(t, Config{Socket: socket, ContainerID: me})
	check := func(want string) container {
		t.Helper()
		u := next()
		if u.Engine != "shared" || u.ID != "test-engine" || u.Other != 1 || len(u.Containers) != 1 || u.SelfProject != "dev" || u.SelfService != "app" {
			t.Fatalf("incorrect engine scope: %+v", u)
		}
		c := u.Containers[0]
		if c.ID != db || c.Node.Status != want || c.Node.Product != "postgresql" || c.Project != "dev" || c.Service != "db" || c.Number != "1" || c.Depends != "cache:service_started:false" || !slices.Equal(c.Files, []string{"/workspace/compose.yaml", "/workspace/override.yml"}) {
			t.Fatalf("want %s, got %+v", want, c)
		}
		if strings.Contains(c.Node.String(), "do-not-show") {
			t.Error("environment or argv on the map")
		}
		if c.Node.Status == "failing" && !strings.Contains(c.Node.Reason, "password=qa-state-marker") {
			t.Errorf("missing container error in %q", c.Node.Reason)
		}
		return c
	}
	logs := func(c container) {
		t.Helper()
		var lines []*fleetgrpc.AppLogLine
		err := c.Target.Logs(t.Context(), 25, false, func(l *fleetgrpc.AppLogLine) { lines = append(lines, l) })
		if err != nil || len(lines) != 2 || !lines[0].Previous || lines[1].Previous || lines[1].Text != "warning password=qa-log-marker" {
			t.Fatalf("logs %v: %v", lines, err)
		}
	}
	c := check("running")
	logs(c)
	if err := c.Target.Action(t.Context(), "stop"); err != nil {
		t.Fatal(err)
	}
	if err := c.Target.Action(t.Context(), "restart"); err == nil || strings.Contains(err.Error(), "do-not-show") {
		t.Errorf("restart error was not sanitized: %v", err)
	}
	if err := c.Target.Action(t.Context(), "../../other/stop"); err == nil {
		t.Error("arbitrary action accepted")
	}
	stage.Store(1)
	events <- "kill"
	events <- "die"
	stopped := check("stopped")
	logs(stopped)
	if err := stopped.Target.Action(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	stage.Store(2)
	events <- "start"
	restarted := check("running")
	if c.Started == restarted.Started || c.Node.Status != "running" || stopped.Node.Status != "stopped" {
		t.Fatal("restart mutated previous observation or lost change of generation")
	}
	stage.Store(3)
	events <- "die"
	check("failing")
	if tops.Load() != 2 || posts.Load() != 3 {
		t.Errorf("top requests=%d actions=%d", tops.Load(), posts.Load())
	}
	// docker kill --signal=HUP can just reload configuration. Once
	// the program was seen alive again, a future die is a new event.
	stage.Store(2)
	events <- "start"
	check("running")
	events <- "kill"
	check("running")
	stage.Store(3)
	events <- "die"
	check("failing")
	// Lose an event during a disconnect. The next list must remove db.
	stage.Store(4)
	events <- ""
	if u := next(); len(u.Containers) != 0 || subscriptions.Load() < 2 {
		t.Fatalf("no fresh snapshot on reconnect: %+v", u)
	}
}

func TestDockerStats(t *testing.T) {
	id := strings.Repeat("a", 64)
	var seq atomic.Int32
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/"+id+"/stats" || r.URL.Query().Get("one-shot") != "true" || r.URL.Query().Get("stream") != "false" {
			t.Errorf("unexpected request %v", r.URL)
		}
		n := seq.Add(1)
		fmt.Fprintf(w, `{"cpu_stats":{"cpu_usage":{"total_usage":%d},"online_cpus":4,"system_cpu_usage":%d},"memory_stats":{"usage":300,"stats":{"inactive_file":100}}}`, n*15, n*120)
	})
	api := newDockerAPI(socket)
	defer api.client.CloseIdleConnections()
	c := container{ID: id, Node: &fleetgrpc.AppNode{Status: "running"}}
	v := dockerView{api: api, update: engineUpdate{Containers: []container{c}}, entries: map[string]*dockerEntry{id: {container: c}}}
	v.sample(t.Context())
	first := v.update.Containers[0].Node
	v.sample(t.Context())
	second := v.update.Containers[0].Node
	if c.Node.Memory != nil || first.GetMemory() != 200 || first.Cpu != nil || second.GetCpu() != 50 {
		t.Errorf("first=%v second=%v", first, second)
	}
}

func TestDockerDenied(t *testing.T) {
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret", http.StatusForbidden)
	})
	u := testDockerWatch(t, Config{Private: true, Socket: socket})()
	if u.Engine != "denied" || u.Socket != "" || u.User == "" {
		t.Fatalf("HTTP denial must not request a privileged socket retry: %+v", u)
	}
	if !strings.Contains(u.Detail, "policy") || strings.Contains(u.Detail, "secret") {
		t.Error("HTTP denial should point to the engine policy without displaying the response")
	}
}

func TestDockerNonComposeHost(t *testing.T) {
	me := strings.Repeat("a", 64)
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			fmt.Fprint(w, "OK")
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q}`, me)
		default:
			t.Errorf("unrelated host request %v", r.URL)
		}
	})
	u := testDockerWatch(t, Config{Host: true, ContainerID: me, Socket: socket})()
	if u.Engine != "" || len(u.Containers) != 0 {
		t.Fatalf("unexpected host view: %+v", u)
	}
}

// A project name can be reused. Two missing working_dir labels are not
// evidence that a container belongs to the workspace.
func TestDockerSiblingsWithoutDirectory(t *testing.T) {
	for _, host := range []bool{true, false} {
		t.Run(fmt.Sprint("host=", host), func(t *testing.T) {
			me, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
			const labels = `"Labels":{"com.docker.compose.project":"shop"}`
			path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ping":
				case "/containers/" + me + "/json":
					fmt.Fprintf(w, `{"Id":%q,"Config":{%s}}`, me, labels)
				case "/info":
					fmt.Fprint(w, `{"ID":"engine"}`)
				case "/events":
					if host {
						t.Error("subscribed to host events by project name alone")
					}
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case "/containers/json":
					if host {
						t.Error("listed host containers by project name alone")
					}
					fmt.Fprintf(w, `[{"Id":%q,%s},{"Id":%q,%s}]`, me, labels, other, labels)
				default:
					t.Errorf("accessed an unrelated container: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			u := testDockerWatch(t, Config{Host: host, Socket: path, ContainerID: me})()
			if len(u.Containers) != 0 || !strings.Contains(u.Detail, "directory") || !u.ambiguous {
				t.Errorf("missing scope warning or visible services: %q, %d", u.Detail, len(u.Containers))
			}
		})
	}
}

func TestDockerSiblingsRecoverAfterHostOutage(t *testing.T) {
	me, db := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var pings atomic.Int32
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			if pings.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Config":{"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/workspace"}}}`, me)
		case "/info":
			fmt.Fprint(w, `{"ID":"engine"}`)
		case "/events":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q,"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/workspace"}}]`, db)
		case "/containers/" + db + "/json":
			fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running"}}`, db)
		default:
			t.Errorf("unexpected request %v", r.URL)
		}
	})
	next := testDockerWatch(t, Config{Host: true, ContainerID: me, Socket: socket})
	if u := next(); u.Engine != "none" || len(u.Containers) != 0 {
		t.Fatalf("temporary failure ended the sibling watch: %+v", u)
	}
	if u := next(); u.Engine != "shared" || len(u.Containers) != 1 || u.Containers[0].ID != db {
		t.Fatalf("missing sibling after recovery: %+v", u)
	}
}

// Even if the daemon ignores a list filter, the host source must never
// inspect a container outside the instance's own Compose project.
func TestDockerEngines(t *testing.T) {
	for _, tc := range []struct {
		name          string
		host, private bool
		engine        string
		want          int
	}{
		{"inner", false, false, "own", 2},
		{"vm", false, false, "own", 2},
		{"pod", false, true, "own", 2},
		{"siblings", true, false, "shared", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			me, db, other := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
			if tc.name == "vm" {
				// Coder can run directly on a VM, with no hostname
				// mount to identify a containing Docker container.
				me = ""
			}
			socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ping":
					fmt.Fprint(w, "OK")
				case "/info":
					fmt.Fprint(w, `{"ID":"engine"}`)
				case "/containers/" + me + "/json":
					if tc.private {
						t.Error("unexpected lookup of a pod on its own engine")
					}
					if !tc.host {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					fmt.Fprintf(w, `{"Id":%q,"Config":{"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/workspace"}}}`, me)
				case "/events", "/containers/json":
					if tc.host && !strings.Contains(r.URL.Query().Get("filters"), "com.docker.compose.project=dev") {
						t.Error("missing host project filter")
					}
					if r.URL.Path == "/events" {
						w.(http.Flusher).Flush()
						<-r.Context().Done()
						return
					}
					fmt.Fprintf(w, `[{"Id":%q,"Labels":{"com.docker.compose.project":"dev","com.docker.compose.project.working_dir":"/workspace"}},{"Id":%q}]`, db, other)
				case "/containers/" + db + "/json", "/containers/" + other + "/json":
					id := strings.Split(r.URL.Path, "/")[2]
					if tc.host && id != db {
						t.Error("inspected unrelated host container")
					}
					fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running"}}`, id)
				default:
					t.Errorf("unexpected request %v", r.URL)
				}
			})
			u := testDockerWatch(t, Config{Host: tc.host, Private: tc.private, ContainerID: me, Socket: socket})()
			if u.Engine != tc.engine || len(u.Containers) != tc.want {
				t.Fatalf("unexpected view: %+v", u)
			}
		})
	}
}

func TestDockerLostScope(t *testing.T) {
	me, peer := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var detached, observed, touched atomic.Bool
	events := make(chan struct{}, 1)
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		const network = `"NetworkSettings":{"Networks":{"project":{}}}`
		owner := `"Labels":{"com.docker.compose.project.working_dir":"/workspaces/shop"}`
		networks := network
		if detached.Load() {
			networks = `"NetworkSettings":{"Networks":{}}`
			owner = `"Labels":{"com.docker.compose.project.working_dir":"/workspaces/elsewhere"}`
		}
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"engine"}`)
		case "/events":
			var filters map[string][]string
			if json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters) == nil && slices.Contains(filters["type"], "network") && slices.Contains(filters["event"], "disconnect") {
				observed.Store(true)
			}
			w.(http.Flusher).Flush()
			select {
			case <-events:
				fmt.Fprintf(w, "{\"Type\":\"network\",\"Action\":\"disconnect\",\"Actor\":{\"ID\":%q,\"Attributes\":{\"container\":%q}}}\n", strings.Repeat("c", 64), me)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
			}
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q,%s},{"Id":%q,%s,%s}]`, me, networks, peer, network, owner)
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,%s}`, me, networks)
		case "/containers/" + peer + "/json":
			if detached.Load() {
				touched.Store(true)
			}
			fmt.Fprintf(w, `{"Id":%q,%s,"Config":{%s},"State":{"Status":"running"}}`, peer, network, owner)
		default:
			touched.Store(true)
		}
	})
	next := testDockerWatch(t, Config{Socket: socket, ContainerID: me, Workspace: "/workspaces/shop"})
	first := next()
	if len(first.Containers) != 1 {
		t.Fatalf("missing network peer: %+v", first)
	}
	handle := first.Containers[0].Target
	detached.Store(true)
	// The action can arrive before the disconnect event.
	if handle.Action(t.Context(), "stop") == nil || handle.Logs(t.Context(), 1, true, func(*fleetgrpc.AppLogLine) {}) == nil || touched.Load() {
		t.Error("inspected or used a target after ownership was lost")
	}
	if !observed.Load() {
		t.Error("network changes are not watched")
	}
	events <- struct{}{}
	if u := next(); len(u.Containers) != 0 || u.Other != 1 || u.Engine != "shared" {
		t.Fatalf("detached peer still visible: %+v", u)
	}
}

func TestDockerStaleAction(t *testing.T) {
	id := strings.Repeat("a", 64)
	var posts atomic.Int32
	api := newDockerAPI(testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			return
		}
		fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running","StartedAt":"2026-12-31T00:00:10Z"}}`, id)
	}))
	defer api.client.CloseIdleConnections()
	i := dockerInspect{}
	i.ID, i.State.Status = id, "running"
	i.State.StartedAt = time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	c := api.describe(t.Context(), &i, dockerScope{}, container{}, exitUnobserved)
	if err := c.Target.Action(t.Context(), "restart"); err == nil || posts.Load() != 0 {
		t.Fatal("restarted a new generation using the old target")
	}
}

func TestDockerReconnectCannotWidenScope(t *testing.T) {
	me, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var loseSelf, inspected atomic.Bool
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"shared"}`)
		case "/containers/" + me + "/json":
			if loseSelf.Load() {
				w.WriteHeader(http.StatusNotFound)
			} else {
				fmt.Fprintf(w, `{"Id":%q}`, me)
			}
		case "/events":
			w.(http.Flusher).Flush()
			if loseSelf.Load() {
				<-r.Context().Done()
			}
		case "/containers/json":
			if loseSelf.Load() {
				fmt.Fprintf(w, `[{"Id":%q}]`, other)
			} else {
				fmt.Fprintf(w, `[{"Id":%q},{"Id":%q}]`, me, other)
				loseSelf.Store(true)
			}
		case "/containers/" + other + "/json":
			inspected.Store(true)
			fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running"}}`, other)
		}
	})
	next := testDockerWatch(t, Config{Socket: socket, ContainerID: me})
	if first := next(); first.Engine != "shared" || first.Other != 1 {
		t.Fatal(first)
	}
	if changed := next(); changed.Engine == "own" || len(changed.Containers) > 0 || inspected.Load() {
		t.Fatal("a missing self after reconnect exposed the whole shared engine")
	}
}

func TestDockerAmbiguousSelf(t *testing.T) {
	me, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var inspected atomic.Bool
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"shared"}`)
		case "/containers/" + me + "/json":
			w.WriteHeader(http.StatusNotFound)
		case "/events":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q},{"Id":%q}]`, me, other)
		case "/containers/" + other + "/json":
			inspected.Store(true)
			fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running"}}`, other)
		}
	})
	if u := testDockerWatch(t, Config{Socket: socket, ContainerID: me})(); u.Engine == "own" || inspected.Load() {
		t.Fatal("trusted a 404 even though the engine lists the instance itself")
	}
}

func TestWorkspaceMount(t *testing.T) {
	me := strings.Repeat("a", 64)
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Mounts":[
				{"Type":"bind","Source":"/checkout","Destination":"/work/repo"},
				{"Type":"volume","Source":"/other","Destination":"/private"},
				{"Type":"bind","Source":"/bad","Destination":"/work/.."}
			]}`, me)
		default:
			t.Errorf("unexpected lookup %s", r.URL)
		}
	})
	t.Setenv("DOCKER_HOST", "unix://"+socket)
	t.Setenv("DOCKER_CONTEXT", "")
	if got := WorkspaceMount(t.Context(), me, "/checkout"); got != "/work/repo" {
		t.Errorf("missing workspace: %q", got)
	}
	for _, dir := range []string{"/checkout-other", "/other", "/bad", "", "relative"} {
		if got := WorkspaceMount(t.Context(), me, dir); got != "" {
			t.Errorf("accepted %q as %q", dir, got)
		}
	}
}

func TestPodmanStopWithoutKillEvent(t *testing.T) {
	// Podman can report just "die", even after a successful POST /stop.
	// A program handling SIGTERM can return any non-zero exit code.
	i := dockerInspect{Path: "postgres"}
	i.ID = strings.Repeat("b", 64)
	i.State.Status, i.State.StartedAt = "running", time.Unix(100, 0).UTC()
	var refuse atomic.Bool
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/" + i.ID + "/json":
			fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"running","StartedAt":"1970-01-01T00:01:40Z"}}`, i.ID)
		case "/containers/" + i.ID + "/stop":
			if refuse.Load() {
				w.WriteHeader(http.StatusForbidden)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	d := newDockerAPI(socket)
	defer d.client.CloseIdleConnections()
	describe := func(prev container) container {
		return d.describe(t.Context(), &i, dockerScope{}, prev, exitedOnOwn)
	}
	for _, failed := range []bool{false, true} {
		refuse.Store(failed)
		i.State = dockerState{Status: "running", StartedAt: time.Unix(100, 0).UTC()}
		running := describe(container{})
		if err := running.Target.Action(t.Context(), "stop"); (err != nil) != failed {
			t.Fatal(err)
		}
		i.State.Status, i.State.ExitCode = "exited", 2
		stopped := describe(describe(running))
		want := "stopped"
		if failed {
			want = "failing"
		}
		if stopped.Node.Status != want {
			t.Errorf("after stop (failed=%t), got %s, want %s", failed, stopped.Node.Status, want)
		}
		i.State.StartedAt = time.Unix(101, 0).UTC()
		if describe(stopped).Node.Status != "failing" {
			t.Error("stop hid a subsequent crash")
		}
	}
}

func TestDockerUnverifiedPeer(t *testing.T) {
	// A socket relay outside the PID namespace may hide our own
	// container. A 404 alone must never make its engine private.
	var listed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			return
		}
		if r.URL.Path == "/info" || r.URL.Path == "/containers/json" {
			listed.Store(true)
			fmt.Fprint(w, "{}")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	d := newDockerAPI("/outside")
	d.client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}
	defer d.client.CloseIdleConnections()
	scope := dockerScope{self: strings.Repeat("f", 64)}
	if err := d.watch(t.Context(), Config{}, &scope, func(engineUpdate) {}); err == nil || listed.Load() {
		t.Fatal("trusted a socket with no local peer and no instance")
	}
}

func TestDockerDuplicateWorkspace(t *testing.T) {
	me, foreignDev, owned, unknown := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	var inspected atomic.Bool
	path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		const project = `"com.docker.compose.project.working_dir":"/workspaces/shop"`
		const myMount = `"Mounts":[{"Type":"bind","Source":"/one/shop","Destination":"/workspaces/shop"}]`
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"shared"}`)
		case "/events":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,%s}`, me, myMount)
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q,%s},
			{"Id":%q,"Labels":{"devcontainer.local_folder":"/two/shop"},"Mounts":[{"Type":"bind","Source":"/two/shop","Destination":"/workspaces/shop"}]},
			{"Id":%q,"Labels":{%s},%s},{"Id":%q,"Labels":{%s}}]`, me, myMount, foreignDev, owned, project, myMount, unknown, project)
		case "/containers/" + owned + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Path":"postgres","Config":{"Labels":{%s}},%s,"State":{"Status":"running"}}`, owned, project, myMount)
		default:
			inspected.Store(true)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	u := testDockerWatch(t, Config{ContainerID: me, Socket: path, Workspace: "/workspaces/shop"})()
	if inspected.Load() || len(u.Containers) != 1 || u.Containers[0].ID != owned || u.Other != 2 || u.Detail == "" {
		t.Error("path shared by two checkouts is not proof of ownership", u.Other, u.Detail)
	}
	// A hidden project isn't down. Never suggest recreating its services.
	cfg := Config{Workspace: t.TempDir()}
	file := writeCompose(t, cfg.Workspace, shop)
	now := time.Now()
	var h History
	h.dockerPart(cfg, engineUpdate{Engine: "shared", ID: u.ID, Containers: []container{serviceContainer(file, "app", now)}}, true, now)
	if p := h.dockerPart(cfg, u, true, now); len(p.Nodes) != 1 || len(h.Projects) != 1 {
		t.Errorf("ambiguous history exposed as stopped or lost: %d nodes, %d saved", len(p.Nodes), len(h.Projects))
	}
}

func TestDockerReconnectDuringSharedProjectTeardown(t *testing.T) {
	me, peer, db := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	var lists, inspections atomic.Int32
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			fmt.Fprint(w, `{"ID":"shared"}`)
		case "/events":
			http.NotFound(w, r) // force listing again on a fresh connection
		case "/containers/" + me + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Mounts":[{"Type":"bind","Source":"/one","Destination":"/src"}]}`, me)
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q},{"Id":%q,"Labels":{
				"com.docker.compose.project":"other","com.docker.compose.service":"db",
				"com.docker.compose.project.working_dir":"/src","com.docker.compose.project.config_files":"/src/compose.yaml"}}`, me, db)
			if lists.Add(1) == 1 {
				fmt.Fprintf(w, `,{"Id":%q,"Labels":{"devcontainer.local_folder":"/two"},"Mounts":[{"Type":"bind","Source":"/two","Destination":"/src"}]}`, peer)
			}
			fmt.Fprint(w, "]")
		default:
			inspections.Add(1)
			http.NotFound(w, r)
		}
	})
	next := testDockerWatch(t, Config{ContainerID: me, Socket: socket, Workspace: "/src"})
	for _, wantOther := range []uint32{2, 1} {
		u := next()
		if u.Other != wantOther || !u.ambiguous || inspections.Load() != 0 {
			t.Fatalf("adopted a disputed project on reconnect: %d hidden, %d inspected", u.Other, inspections.Load())
		}
	}
}

func TestDockerWithoutCgroups(t *testing.T) {
	id := strings.Repeat("b", 64)
	var queried atomic.Bool
	socket := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/info":
			io.WriteString(w, `{"CgroupDriver":"none","SecurityOptions":["name=rootless"]}`)
		case "/events":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/containers/json":
			fmt.Fprintf(w, `[{"Id":%q}]`, id)
		case "/containers/" + id + "/json":
			fmt.Fprintf(w, `{"Id":%q,"Path":"postgres","State":{"Status":"running"}}`, id)
		case "/containers/" + id + "/stats":
			queried.Store(true)
			io.WriteString(w, `{"memory_stats":{"usage":123456789}}`)
		default:
			http.NotFound(w, r)
		}
	})
	u := testDockerWatch(t, Config{Private: true, Socket: socket})()
	if len(u.Containers) != 1 {
		t.Fatal("missing service")
	}
	c := u.Containers[0]
	v := dockerView{api: u.api, update: u, entries: map[string]*dockerEntry{id: {container: c}}}
	v.sample(t.Context())
	if queried.Load() || v.update.Containers[0].Node.Memory != nil || !strings.Contains(u.Detail, "CPU") {
		t.Error("showed instance totals as per-container stats or did not explain their absence")
	}
}

// Connecting only the workspace changes reachability for every service.
// The event names the workspace and leaves their cached inspections clean.
func TestDockerSharedNetworkChange(t *testing.T) {
	me, db := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, host := range []bool{false, true} {
		t.Run(fmt.Sprintf("host=%t", host), func(t *testing.T) {
			var connected atomic.Bool
			var detached atomic.Bool
			var replaced atomic.Bool
			const labels = `"Labels":{"com.docker.compose.project":"shop","com.docker.compose.project.working_dir":"/workspace"}`
			path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				net := `"NetworkSettings":{"Networks":{"app":{"NetworkID":"shop","IPAddress":"172.23.0.4"}}}`
				if detached.Load() {
					net = `"NetworkSettings":{"Networks":{}}`
				} else if replaced.Load() {
					net = strings.Replace(net, "shop", "replacement", 1)
				}
				switch r.URL.Path {
				case "/containers/json":
					networks := "{}"
					if connected.Load() {
						networks = `{"app":{"NetworkID":"shop","IPAddress":"172.23.0.2"}}`
					}
					fmt.Fprintf(w, `[{"Id":%q,%s,"NetworkSettings":{"Networks":%s}},{"Id":%q,%s,%s}]`, me, labels, networks, db, labels, net)
				case "/containers/" + db + "/json":
					fmt.Fprintf(w, `{"Id":%q,"Path":"postgres",%s,"Config":{%s,"ExposedPorts":{"5432/tcp":{}}},"State":{"Status":"running"}}`, db, net, labels)
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			})
			v := dockerView{api: newDockerAPI(path), scope: dockerScope{host: host, shared: true, project: "shop", projectDir: "/workspace", self: me}}
			defer v.api.client.CloseIdleConnections()
			for _, state := range []string{"apart", "together", "detached", "replaced", "together", "apart"} {
				connected.Store(state != "apart")
				detached.Store(state == "detached")
				replaced.Store(state == "replaced")
				if err := v.refresh(t.Context(), map[string]bool{me: true}); err != nil || len(v.update.Containers) != 1 {
					t.Fatalf("missing service: %v", err)
				}
				n := v.update.Containers[0].Node
				on := state == "together"
				if slices.Contains(n.Forwardable, 5432) != on || slices.Contains(n.Actions, "forward") != on {
					t.Errorf("%s: offered %v", state, n.Forwardable)
				}
				if strings.Contains(v.update.Detail, "network") == on || !host && !strings.Contains(v.update.Detail, "shell") {
					t.Errorf("%s: wrong explanation of unavailable actions: %q", state, v.update.Detail)
				}
			}
		})
	}
}
