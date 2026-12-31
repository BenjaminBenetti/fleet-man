package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type appTestStream[T any] struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan *T
}

func (s *appTestStream[T]) Context() context.Context { return s.ctx }
func (s *appTestStream[T]) Send(f *T) error {
	select {
	case s.sent <- f:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

type testApplication struct {
	*service
	opens chan *appTestPipe
	stage chan struct{}
}

type appTestPipe struct {
	net.Conn
	launch   applicationLaunch
	commands chan appview.Command
}

func appTest(t *testing.T, run func(*testing.T, *testApplication)) {
	t.Helper()
	isolateFleetDir(t)
	seedForwardInstance(t)
	synctest.Test(t, func(t *testing.T) {
		a := &testApplication{
			service: &service{applications: newApplicationHub(), bgCtx: t.Context()},
			opens:   make(chan *appTestPipe, 4), stage: make(chan struct{}, 4),
		}
		h := a.applications
		h.open = func(ctx context.Context, _ *fleet.Instance, launch applicationLaunch) (io.ReadWriteCloser, error) {
			daemon, helper := net.Pipe()
			p := &appTestPipe{helper, launch, make(chan appview.Command, 32)}
			a.opens <- p
			go func() {
				defer close(p.commands)
				defer helper.Close()
				r := appview.NewReader(helper)
				for {
					var c appview.Command
					if r.Read(&c) != nil {
						return
					}
					select {
					case p.commands <- c:
					case <-ctx.Done():
						return
					}
				}
			}()
			return daemon, nil
		}
		h.stage = func(context.Context, *fleet.Instance) (bool, error) {
			a.stage <- struct{}{}
			return true, nil
		}
		h.siblings = func(context.Context, appview.Config, []byte, <-chan appview.Command, func(appview.Event) error) error {
			return nil
		}
		defer func() { a.applications.close() }()
		run(t, a)
	})
}

func (a *testApplication) watch(t *testing.T, contexts ...string) (chan *fleetgrpc.ApplicationFrame, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	stream := &appTestStream[fleetgrpc.ApplicationFrame]{ctx: ctx, sent: make(chan *fleetgrpc.ApplicationFrame)}
	go func() {
		defer close(stream.sent)
		req := &fleetgrpc.WatchApplicationRequest{Fleet: "alpha", Instance: "i1", Contexts: contexts}
		if err := a.WatchApplication(req, stream); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("watch: %v", err)
		}
	}()
	synctest.Wait()
	return stream.sent, cancel
}

func (p *appTestPipe) send(t *testing.T, event appview.Event) {
	t.Helper()
	if err := appview.Write(p, event); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func (p *appTestPipe) next(t *testing.T, op string) appview.Command {
	t.Helper()
	for c := range p.commands {
		if c.Op == op {
			return c
		}
		if c.Op != "contexts" {
			t.Fatalf("want %s, got %s", op, c.Op)
		}
	}
	t.Fatalf("helper closed before %s", op)
	return appview.Command{}
}

func (p *appTestPipe) hello(t *testing.T) appview.Command {
	t.Helper()
	// An older or user-installed helper may advertise its own directory.
	if err := appview.Write(p, map[string]any{"ready": appview.Protocol, "build": appview.HelperBuild(), "workspace": "/workspace"}); err != nil {
		t.Fatal(err)
	}
	c := p.next(t, "open")
	if c.Config == nil || c.Config.ContainerID != "c1" || c.Config.Host {
		t.Fatalf("bad config: %+v", c.Config)
	}
	return c
}

func appSnapshot(engine string) appview.Event {
	return appview.Event{Frame: &fleetgrpc.ApplicationFrame{
		Snapshot: true, Sources: &fleetgrpc.AppSources{Helper: "ready", Engine: engine},
		Groups: []*fleetgrpc.AppGroup{{Id: "g"}},
		Nodes:  []*fleetgrpc.AppNode{{Id: "n", Group: "g", Status: "running", Actions: []string{"logs", "stop"}}},
	}}
}

func TestApplicationRejectsNullEntries(t *testing.T) {
	for _, line := range []string{
		`{"frame":{"nodes":[null]}}`,
		`{"frame":{"groups":[null]}}`,
		`{"frame":{"edges":[null]}}`,
		`{"frame":{"sources":{"helper":"ready","files":[null]}}}`,
		`{"frame":{"sources":{"helper":"ready","clusters":[null]}}}`,
		`{"id":1,"logs":{"lines":[null]}}`,
	} {
		w := &applicationWatch{ctx: t.Context(), hub: newApplicationHub(), applicationHistory: &applicationHistory{}}
		s := w.source(false)
		if err := s.accept(appSnapshot("own")); err != nil {
			t.Fatal(err)
		}
		var event appview.Event
		if err := appview.NewReader(strings.NewReader(line)).Read(&event); err != nil {
			t.Fatal(err)
		}
		if err := s.accept(event); err == nil {
			t.Errorf("accepted invalid helper event %s", line)
		}
		s.cancel()
	}
}

func TestApplicationSharedHelper(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		first, cancel := a.watch(t, "remote-b")
		if f := <-first; !f.Snapshot || f.Sources.GetHelper() != "starting" {
			t.Fatalf("first frame: %v", f)
		}
		p := <-a.opens
		if c := p.hello(t); !slices.Equal(c.Contexts, []string{"remote-b"}) {
			t.Fatalf("open contexts: %v", c.Contexts)
		}
		p.send(t, appSnapshot("own"))
		if f := <-first; f.Snapshot || len(f.Nodes) != 1 {
			t.Fatalf("first delta: %v", f)
		}
		second, leave := a.watch(t, "remote-a")
		if f := <-second; !f.Snapshot || len(f.Nodes) != 1 || len(a.opens) != 0 {
			t.Fatalf("second viewer: %v, opens: %d", f, len(a.opens))
		}
		for {
			c := p.next(t, "contexts")
			if slices.Equal(c.Contexts, []string{"remote-a", "remote-b"}) {
				break
			}
		}
		cancel()
		synctest.Wait()
		if c := p.next(t, "contexts"); !slices.Equal(c.Contexts, []string{"remote-a"}) {
			t.Fatalf("after leaving: %v", c.Contexts)
		}
		leave()
		synctest.Wait()
		if c := p.next(t, "contexts"); len(c.Contexts) > 0 {
			t.Fatal("contacting remote cluster without a viewer")
		}
		time.Sleep(a.applications.linger - time.Millisecond)
		again, finish := a.watch(t)
		if f := <-again; !f.Snapshot || len(f.Nodes) != 1 || len(a.opens) != 0 {
			t.Fatalf("rejoin: %v, opens: %d", f, len(a.opens))
		}
		time.Sleep(2 * time.Second)
		p.next(t, "ping")
		p.send(t, appview.Event{Pong: true})
		finish()
		synctest.Wait()
		time.Sleep(a.applications.linger)
		synctest.Wait()
		p.next(t, "ping")
		p.send(t, appview.Event{Pong: true})
		if len(a.applications.watches) != 1 || len(a.opens) != 0 {
			t.Fatal("closing the last viewer interrupted collection")
		}
		a.collect(t, false)
		if c := p.next(t, "contexts"); c.Collect {
			t.Fatal("off did not reach the helper")
		}
		time.Sleep(a.applications.linger)
		synctest.Wait()
		if _, ok := <-p.commands; ok || len(a.applications.watches) != 0 {
			t.Fatal("disabled helper outlived linger")
		}
	})
}

func TestApplicationSlowViewer(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		slow, cancel := a.watch(t)
		defer cancel()
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		fast, stop := a.watch(t)
		defer stop()
		<-fast
		for i := range 100 {
			p.send(t, appview.Event{Frame: &fleetgrpc.ApplicationFrame{
				Nodes: []*fleetgrpc.AppNode{{Id: "n", Name: fmt.Sprint(i)}},
			}})
			if f := <-fast; len(f.Nodes) != 1 || f.Nodes[0].Name != fmt.Sprint(i) {
				t.Fatalf("fast viewer: %v", f)
			}
		}
		if f := <-slow; !f.Snapshot {
			t.Fatal("missing initial snapshot")
		}
		if f := <-slow; len(f.Nodes) != 1 || f.Nodes[0].Name != "99" {
			t.Fatalf("not conflated: %v", f)
		}
		p.send(t, appview.Event{Frame: &fleetgrpc.ApplicationFrame{More: true, RemovedNodes: []string{"n"}}})
		select {
		case <-slow:
			t.Fatal("partial frame escaped")
		default:
		}
		p.send(t, appview.Event{Frame: &fleetgrpc.ApplicationFrame{RemovedGroups: []string{"g"}}})
		for _, viewer := range []chan *fleetgrpc.ApplicationFrame{slow, fast} {
			if f := <-viewer; len(f.RemovedNodes) != 1 || len(f.RemovedGroups) != 1 {
				t.Fatalf("incomplete update: %v", f)
			}
		}
	})
}

func TestApplicationRefreshesOlderBuildWithSameProtocol(t *testing.T) {
	for _, build := range []string{"", "old-release"} {
		appTest(t, func(t *testing.T, a *testApplication) {
			frames, stop := a.watch(t)
			defer stop()
			<-frames
			stale := <-a.opens
			if err := appview.Write(stale, map[string]any{"ready": appview.Protocol, "build": build}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if len(a.stage) != 1 || len(stale.commands) != 0 {
				t.Fatalf("opened an old helper after a daemon upgrade (build %q)", build)
			}
			<-frames
			current := <-a.opens
			current.hello(t)
			current.send(t, appSnapshot("own"))
			if f := <-frames; f.Sources.GetHelper() != "ready" {
				t.Fatal("viewer did not recover after the upgrade")
			}
		})
	}
}

func TestApplicationRetriesInterruptedInstall(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		h := a.applications
		open := h.open
		var installed bool
		attempts := 0
		h.open = func(ctx context.Context, inst *fleet.Instance, launch applicationLaunch) (io.ReadWriteCloser, error) {
			if !installed {
				return nil, io.EOF
			}
			return open(ctx, inst, launch)
		}
		h.stage = func(context.Context, *fleet.Instance) (bool, error) {
			attempts++
			if attempts == 1 {
				return false, io.ErrUnexpectedEOF
			}
			installed = true
			return true, nil
		}
		frames, stop := a.watch(t)
		defer stop()
		deadline := time.After(time.Minute)
		var advice string
		for {
			select {
			case p := <-a.opens:
				p.hello(t)
				p.send(t, appSnapshot("own"))
			case f := <-frames:
				if f.Sources.GetHelper() == "failed" {
					advice = f.Sources.GetDetail()
				}
				if f.Sources.GetHelper() == "ready" {
					if !strings.Contains(advice, "running") || !strings.Contains(advice, "free space") {
						t.Errorf("missing advice for a stopped instance or failed install: %q", advice)
					}
					return
				}
			case <-deadline:
				t.Fatalf("helper unavailable after network recovery, %d installs", attempts)
			}
		}
	})
}

func TestApplicationReconnectAndMemory(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		stale := <-a.opens
		stale.send(t, appview.Event{Ready: appview.Protocol + 1})
		<-a.stage
		<-frames
		p := <-a.opens
		if !p.launch.home {
			t.Fatal("did not retry with home copy")
		}
		p.hello(t)
		history := json.RawMessage(`{"Projects":[{"Name":"shop"}]}`)
		p.send(t, appview.Event{History: history})
		p.send(t, appSnapshot("own"))
		<-frames
		p.Close()
		synctest.Wait()
		if f := <-frames; f.Sources.GetHelper() != "failed" || len(f.RemovedNodes) != 0 {
			t.Fatalf("on helper death: %v", f)
		}
		time.Sleep(a.applications.retry)
		next := <-a.opens
		if got := next.hello(t).History; string(got) != string(history) || len(a.stage) != 0 {
			t.Fatalf("on recovery: %s", got)
		}
		next.send(t, appSnapshot("own"))
		<-frames
		a.applications.close()
		synctest.Wait()
		dir := state.ApplicationDir("alpha", "i1")
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("application directory: %v, %v", info, err)
		}
		info, err := os.Stat(filepath.Join(dir, "instance.json"))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("memory: %v, %v", info, err)
		}

		old := a.applications
		h := newApplicationHub()
		h.open, h.stage, h.siblings = old.open, old.stage, old.siblings
		a.applications = h
		after, end := a.watch(t)
		defer end()
		<-after
		restarted := <-a.opens
		if got := restarted.hello(t).History; string(got) != string(history) {
			t.Fatalf("on daemon restart: %s", got)
		}
		restarted.send(t, appSnapshot("own"))
		<-after
		h.destroy("alpha", "i1")
		synctest.Wait()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("destroy left history: %v", err)
		}
		if _, ok := <-after; ok {
			t.Fatal("watch survived destroy")
		}
	})
}

func TestApplicationLeaseAndReplacement(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		<-frames
		time.Sleep(21 * time.Second) // writer accepted the pings, helper stopped replying
		synctest.Wait()
		if f := <-frames; f.Sources.GetHelper() != "failed" {
			t.Fatalf("dead lease: %v", f)
		}
		for c := range p.commands {
			if c.Op != "ping" {
				t.Fatalf("after lease: %s", c.Op)
			}
		}
		next := <-a.opens
		next.hello(t)
		st, err := state.Load()
		if err != nil {
			t.Fatal(err)
		}
		st.Fleets["alpha"].Instances[0].ContainerID = "c2"
		a.applications.onState(st)
		synctest.Wait()
		if _, ok := <-next.commands; ok || len(a.applications.watches) > 0 {
			t.Fatal("helper attached to a replaced instance")
		}
	})
}

func TestApplicationPermissionRetry(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		denied := appSnapshot("denied")
		denied.Frame.Sources.Socket = "/run/docker.sock"
		p.send(t, denied)
		elevated := <-a.opens
		if c := elevated.hello(t); c.Config.Socket != "/run/docker.sock" || c.Config.Workspace != "" {
			t.Fatalf("trusted the user helper to select a root workspace: %v", c.Config)
		}
		elevated.Close()
		synctest.Wait()
		user := <-a.opens
		if user.hello(t).Config.Socket != "" {
			t.Fatal("did not return to the original user")
		}
		user.send(t, denied)
		if f := <-frames; f.Sources.GetEngine() != "denied" || len(a.opens) != 0 {
			t.Fatalf("denied: %v", f)
		}
	})
}

func TestApplicationActionsAndSlowLogs(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		<-frames
		action := func(name, target string) error {
			_, err := a.ApplicationAction(t.Context(), &fleetgrpc.ApplicationActionRequest{
				Fleet: "alpha", Instance: "i1", Action: name, Target: target,
			})
			return err
		}
		for _, tc := range []struct {
			action, target string
			code           codes.Code
		}{
			{"logs", "n", codes.InvalidArgument},
			{"start-file", "../compose.yaml", codes.FailedPrecondition},
			{"restart", "n", codes.FailedPrecondition},
			{"stop", "other", codes.FailedPrecondition},
			{"stop", "host/n", codes.FailedPrecondition},
		} {
			if err := action(tc.action, tc.target); status.Code(err) != tc.code {
				t.Fatalf("%s %q: %v", tc.action, tc.target, err)
			}
		}

		stream := &appTestStream[fleetgrpc.ApplicationLogsReply]{ctx: t.Context(), sent: make(chan *fleetgrpc.ApplicationLogsReply)}
		end := make(chan error, 1)
		go func() {
			end <- a.ApplicationLogs(&fleetgrpc.ApplicationLogsRequest{
				Fleet: "alpha", Instance: "i1", Node: "n", Follow: true, Tail: 72,
			}, stream)
			close(stream.sent)
		}()
		logs := p.next(t, "logs")
		if !logs.Follow || logs.Tail != 72 || logs.Target != "n" {
			t.Fatalf("logs: %+v", logs)
		}
		for i := range 50 {
			p.send(t, appview.Event{ID: logs.ID, Logs: &fleetgrpc.ApplicationLogsReply{
				Lines: []*fleetgrpc.AppLogLine{{Node: "n", Text: fmt.Sprint(i)}},
			}})
		}
		go func() { end <- action("stop", "n") }()
		c := p.next(t, "action")
		if c.ID == logs.ID || c.Action != "stop" || c.Target != "n" {
			t.Fatalf("action: %+v", c)
		}
		p.send(t, appview.Event{ID: c.ID, Done: true})
		if err := <-end; err != nil {
			t.Fatal(err)
		}
		p.send(t, appview.Event{Frame: &fleetgrpc.ApplicationFrame{RemovedNodes: []string{"n"}}})
		if f := <-frames; len(f.RemovedNodes) != 1 {
			t.Fatal("busy logs stalled the map")
		}
		p.send(t, appview.Event{ID: logs.ID, Done: true})
		var got, lost int
		for f := range stream.sent {
			got += len(f.Lines)
			lost += int(f.Dropped)
		}
		if err := <-end; err != nil || lost == 0 || got+lost != 50 {
			t.Fatalf("logs: received %d, dropped %d, error %v", got, lost, err)
		}
	})
}

func TestApplicationHiddenSiblings(t *testing.T) {
	const detail = "Fleet cannot verify the Compose project directory."
	w := applicationWatch{
		applicationHistory: &applicationHistory{},
		main:               appview.NewView(&fleetgrpc.AppSources{Engine: "none", Helper: "ready"}),
		helper:             &applicationSource{},
		siblings:           appview.NewView(&fleetgrpc.AppSources{Engine: "shared", Detail: detail}),
	}
	w.publishLocked()
	if s := w.view.Sources; s.Detail != detail || s.Engine != "none" {
		t.Fatalf("missing explanation for hidden siblings: %v", s)
	}
}

func TestApplicationSiblings(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		commands := make(chan appview.Command, 3)
		a.applications.siblings = func(ctx context.Context, cfg appview.Config, _ []byte, input <-chan appview.Command, send func(appview.Event) error) error {
			if cfg.ContainerID != "c1" || cfg.Workspace != "/ws/alpha/i1" {
				t.Errorf("wrong sibling selector: %+v", cfg)
			}
			e := appSnapshot("shared")
			e.Frame.Sources.Detail = "The instance does not share a network with these services."
			e.Frame.Edges = []*fleetgrpc.AppEdge{{Id: "e", From: "n", To: "n"}}
			if err := send(e); err != nil {
				return err
			}
			for {
				select {
				case <-ctx.Done():
					return nil
				case cmd := <-input:
					commands <- cmd
					if cmd.Op == "logs" {
						_ = send(appview.Event{ID: cmd.ID, Logs: &fleetgrpc.ApplicationLogsReply{
							Lines: []*fleetgrpc.AppLogLine{{Node: cmd.Target}},
						}})
					}
				}
			}
		}
		frames, stop := a.watch(t)
		defer stop()
		next := appview.NewView(nil)
		next.Apply(<-frames)
		if len(next.Nodes) != 0 {
			t.Fatal("siblings visible before the engine was identified")
		}
		select {
		case <-frames:
			t.Fatal("host published provisional ids")
		default:
		}
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		for next.Sources.Helper != "ready" || len(next.Nodes) < 2 {
			next.Apply(<-frames)
		}
		if next.Nodes["host/n"].GetGroup() != "host/g" || next.Edges["host/e"].GetFrom() != "host/n" {
			t.Fatal("unscoped sibling reference")
		}
		ctx, cancel := context.WithCancel(t.Context())
		stream := &appTestStream[fleetgrpc.ApplicationLogsReply]{ctx: ctx, sent: make(chan *fleetgrpc.ApplicationLogsReply)}
		end := make(chan error, 1)
		go func() {
			end <- a.ApplicationLogs(&fleetgrpc.ApplicationLogsRequest{Fleet: "alpha", Instance: "i1", Node: "host/n", Follow: true}, stream)
		}()
		follow := <-commands
		if reply := <-stream.sent; follow.Op != "logs" || follow.Target != "n" || reply.Lines[0].Node != "host/n" {
			t.Fatalf("sibling routing: %+v, %v", follow, reply)
		}
		cancel()
		if err := <-end; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if cmd := <-commands; cmd.Op != "cancel" || cmd.ID != follow.ID {
			t.Fatalf("did not stop following: %+v", cmd)
		}
		p.send(t, appSnapshot("none"))
		next.Apply(<-frames)
		if next.Sources.Engine != "shared" || !strings.Contains(next.Sources.Detail, "host") || !strings.Contains(next.Sources.Detail, "network") ||
			!strings.Contains(next.Sources.TelemetryDetail, "shared") || next.Nodes["host/n"] == nil {
			t.Fatalf("host-only sibling access missing: %v", next.Sources)
		}
		p.send(t, appSnapshot("shared"))
		next.Apply(<-frames)
		if len(next.Nodes) != 1 || next.Nodes["n"] == nil || len(next.Edges) != 0 {
			t.Fatalf("duplicate shared engine: %+v", next)
		}
	})
}

// The same checkout can have a second labelled container during rebuild.
// Always enter the instance whose identity we give the helper for scoping.
func TestApplicationExecPinsContainer(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
printf '%s\n' "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "devcontainer"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	inst := &fleet.Instance{Backend: fleet.BackendDevcontainer, WorkspaceDir: dir, ContainerID: "recorded"}
	pipe, err := openApplication(t.Context(), inst, applicationLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	args, err := io.ReadAll(pipe)
	if err != nil || !strings.Contains(string(args), "--container-id\nrecorded\n") {
		t.Fatalf("exec not bound to instance: %q, %v", args, err)
	}
}

func TestApplicationUsesNewerUserInstall(t *testing.T) {
	dir := t.TempDir()
	system, user := filepath.Join(dir, "system"), filepath.Join(dir, ".fleet/bin/fleet")
	if err := os.MkdirAll(filepath.Dir(user), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{system, user} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$0\" \"$@\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	older := time.Unix(1, 0)
	if err := os.Chtimes(system, older, older); err != nil {
		t.Fatal(err)
	}
	check := func(launch applicationLaunch, want string) {
		t.Helper()
		for _, args := range [][]string{nil, {"attach", "/control", "socket"}} {
			argv := launch.userArgv(args...)
			for i := range argv {
				argv[i] = strings.ReplaceAll(argv[i], "/usr/bin/fleet", system)
			}
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = []string{"HOME=" + dir}
			expected := strings.Join(append([]string{want, "appview"}, args...), " ")
			if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != expected {
				t.Errorf("helper for %+v: got %q, %v, want %q", launch, out, err, expected)
			}
		}
	}
	check(applicationLaunch{}, user)
	check(applicationLaunch{staged: true}, system)
	check(applicationLaunch{staged: true, home: true}, user)
	if err := os.Chmod(user, 0600); err != nil {
		t.Fatal(err)
	}
	check(applicationLaunch{}, system)
}

func TestApplicationCoderDoesNotStartStoppedWorkspace(t *testing.T) {
	dir := t.TempDir()
	for name, script := range map[string]string{
		"coder": `[ "$1" = ssh ] && [ "$2" = --disable-autostart ] && [ "$3" = workspace.main ]`,
		"scp":   `case "$*" in *"ProxyCommand=coder ssh --disable-autostart --stdio %h"*) exit 0;; *) exit 1;; esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("SSH_AUTH_SOCK", "")
	inst := &fleet.Instance{Backend: fleet.BackendCoder, WorkspaceDir: dir, ContainerID: "workspace.main"}
	b := applicationBackend(t.Context(), inst)
	if err := b.ExecCommandQuiet(dir, []string{"fleet", "appview"}).Run(); err != nil {
		t.Error("reconnecting the observer could start a stopped workspace")
	}
	if err := b.ExecCommand(dir, []string{"uname", "-m"}).Run(); err != nil {
		t.Error("probing the installation could start a stopped workspace")
	}
	if err := b.CopyFile(dir, strings.NewReader("helper"), "/tmp/fleet", 0700); err != nil {
		t.Errorf("the helper transfer could start a stopped workspace: %v", err)
	}
}

func TestApplicationSSHUsesPipes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh-config"), []byte("Host test\n  RequestTTY force\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	inst := &fleet.Instance{Backend: fleet.BackendCodespaces, WorkspaceDir: filepath.Join(dir, "project"), ContainerID: "test"}
	pipe, err := openApplication(t.Context(), inst, applicationLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	out, err := io.ReadAll(pipe)
	args := strings.Split(string(out), "\n")
	if err != nil || !slices.Contains(args, "-T") || slices.Contains(args, "-t") {
		t.Fatal("SSH may allocate a terminal for the helper's binary stream")
	}
}

func TestApplicationRootRetryIsOneConnection(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		denied := appSnapshot("denied")
		denied.Frame.Sources.Socket = "/var/run/docker.sock"
		p.send(t, denied)
		elevated := <-a.opens
		if elevated.hello(t).Config.Socket == "" {
			t.Fatal("missing privileged retry")
		}
		elevated.send(t, appSnapshot("shared"))
		<-frames
		elevated.Close()
		synctest.Wait()
		<-frames
		time.Sleep(a.applications.retry)
		if next := <-a.opens; next.launch.socket != "" {
			t.Error("reconnected as root without retrying the user's socket access")
		}
	})
}

func TestApplicationRefusesUntrustedRootRetry(t *testing.T) {
	for _, tc := range []struct{ socket, user string }{
		{"/tmp/user.sock", "dev"}, {"/run/../root/private.sock", "dev"},
		{"/var/run/docker.sock", "root"}, {"/run/docker.sock", "0"},
	} {
		appTest(t, func(t *testing.T, a *testApplication) {
			frames, stop := a.watch(t)
			defer stop()
			<-frames
			p := <-a.opens
			p.hello(t)
			denied := appSnapshot("denied")
			denied.Frame.Sources.Socket, denied.Frame.Sources.User = tc.socket, tc.user
			p.send(t, denied)
			select {
			case <-a.opens:
				t.Errorf("attempted privileged retry for %q as %s", tc.socket, tc.user)
			case f := <-frames:
				if f.Sources.GetEngine() != "denied" {
					t.Fatal("lost denial")
				}
			}
		})
	}
}

func TestApplicationWorkloadGeneration(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		snapshot.Frame.Nodes[0].ActionToken = "current"
		p.send(t, snapshot)
		<-frames
		action := func(token string) error {
			_, err := a.ApplicationAction(t.Context(), &fleetgrpc.ApplicationActionRequest{
				Fleet: "alpha", Instance: "i1", Action: "stop", Target: "n", ActionToken: token,
			})
			return err
		}
		for _, token := range []string{"", "stale"} {
			if err := action(token); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("accepted %q: %v", token, err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- action("current") }()
		cmd := p.next(t, "action")
		if cmd.ActionToken != "current" {
			t.Fatalf("missing token: %+v", cmd)
		}
		p.send(t, appview.Event{ID: cmd.ID, Done: true})
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestApplicationForward(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		n := snapshot.Frame.Nodes[0]
		n.Actions = append(n.Actions, "forward")
		n.ActionToken = "run"
		n.Forwardable = []uint32{8080}
		p.send(t, snapshot)
		<-frames

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream := &appTestStream[fleetgrpc.ApplicationForwardReply]{ctx: ctx, sent: make(chan *fleetgrpc.ApplicationForwardReply)}
		open := func(port uint32, token string) error {
			return a.ApplicationForward(&fleetgrpc.ApplicationForwardRequest{Fleet: "alpha", Instance: "i1", Node: "n", Port: port, ActionToken: token}, stream)
		}
		for _, tc := range []struct {
			port  uint32
			token string
		}{{0, "run"}, {8081, "run"}, {8080, "stale"}, {8080, ""}} {
			if err := open(tc.port, tc.token); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("accepted %+v: %v", tc, err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- open(8080, "run") }()
		cmd := p.next(t, "forward")
		if cmd.Port != 8080 || cmd.Target != "n" || cmd.ActionToken != "run" {
			t.Fatalf("%+v", cmd)
		}
		p.send(t, appview.Event{ID: cmd.ID, Forward: &fleetgrpc.ApplicationForwardReply{Port: 8811}})
		if got := <-stream.sent; got.Port != 8811 {
			t.Fatal(got)
		}
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("did not hold port: %v", err)
		default:
		}
		cancel()
		if c := p.next(t, "cancel"); c.ID != cmd.ID {
			t.Fatal(c)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestApplicationCorrectedType(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		snapshot := appSnapshot("own")
		snapshot.Frame.Groups[0].Kind = "compose"
		n := snapshot.Frame.Nodes[0]
		n.Kind, n.Runtime, n.ActionToken = "service", "python", "run"
		n.Actions = append(n.Actions, "set-kind")
		p.send(t, snapshot)
		<-frames
		second, leave := a.watch(t)
		defer leave()
		<-second
		set := func(token, kind, product string) error {
			_, err := a.ApplicationAction(t.Context(), &fleetgrpc.ApplicationActionRequest{
				Fleet: "alpha", Instance: "i1", Target: "n", Action: "set-kind", ActionToken: token, Kind: kind, Product: product,
			})
			return err
		}
		if err := set("run", "database", "postgresql"); err != nil {
			t.Fatal(err)
		}
		for _, ch := range []chan *fleetgrpc.ApplicationFrame{frames, second} {
			if got := (<-ch).Nodes[0]; !got.Corrected || got.Kind != "database" || got.Product != "postgresql" || got.Runtime != "" {
				t.Fatal(got)
			}
		}
		for _, wrong := range [][3]string{{"stale", "cache", "redis"}, {"run", "container", ""}, {"run", "cache", "postgresql"}, {"run", "", "redis"}, {"run", "queue", "not-in-the-catalogue"}} {
			if err := set(wrong[0], wrong[1], wrong[2]); err == nil {
				t.Fatalf("accepted %v", wrong)
			}
		}
		synctest.Wait()
		if len(p.commands) != 0 {
			t.Fatal("correction sent to helper")
		}
		old := a.applications
		old.close()
		synctest.Wait()
		h := newApplicationHub()
		h.open, h.stage, h.siblings = old.open, old.stage, old.siblings
		a.applications = h
		after, end := a.watch(t)
		defer end()
		<-after
		p = <-a.opens
		if hello := p.hello(t); len(hello.History) > 0 {
			t.Fatal("shared corrections with helper")
		}
		n.Kind, n.Runtime, n.ActionToken = "web", "nodejs", "new"
		p.send(t, snapshot)
		if got := (<-after).Nodes[0]; !got.Corrected || got.Kind != "database" || got.Product != "postgresql" {
			t.Fatalf("after restart: %v", got)
		}
		if err := set("new", "", ""); err != nil {
			t.Fatal(err)
		}
		if got := (<-after).Nodes[0]; got.Corrected || got.Kind != "web" || got.Product != "" || got.Runtime != "nodejs" {
			t.Fatalf("after reset: %v", got)
		}
		dir := state.ApplicationDir("alpha", "i1")
		if _, err := os.Stat(filepath.Join(dir, "corrections.json")); !os.IsNotExist(err) {
			t.Fatalf("reset left file: %v", err)
		}
		if err := set("new", "worker", ""); err != nil {
			t.Fatal(err)
		}
		if got := (<-after).Nodes[0]; got.Kind != "worker" || got.Runtime != "nodejs" || !got.Corrected {
			t.Fatalf("custom type %v", got)
		}
		h.destroy("alpha", "i1")
		synctest.Wait()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("destroy left corrections: %v", err)
		}
	})
}

func TestSiblingForwardUsesInstanceListener(t *testing.T) {
	appTest(t, func(t *testing.T, a *testApplication) {
		configuration := make(chan appview.Config, 1)
		a.applications.siblings = func(ctx context.Context, cfg appview.Config, _ []byte, _ <-chan appview.Command, _ func(appview.Event) error) error {
			configuration <- cfg
			<-ctx.Done()
			return nil
		}
		frames, stop := a.watch(t)
		defer stop()
		<-frames
		p := <-a.opens
		p.hello(t)
		p.send(t, appSnapshot("own"))
		<-frames
		cfg := <-configuration
		if cfg.ForwardSibling == nil {
			t.Fatal("no route to helper")
		}
		ready := make(chan uint32, 1)
		end := make(chan error, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { end <- cfg.ForwardSibling(ctx, "172.19.1.9:80", func(port uint32) { ready <- port }) }()
		cmd := p.next(t, "forward")
		if cmd.Peer != "172.19.1.9:80" || cmd.Target != "" {
			t.Fatalf("wrong peer %+v", cmd)
		}
		p.send(t, appview.Event{ID: cmd.ID, Forward: &fleetgrpc.ApplicationForwardReply{Port: 9876}})
		if got := <-ready; got != 9876 {
			t.Fatal(got)
		}
		cancel()
		if next := p.next(t, "cancel"); next.ID != cmd.ID {
			t.Fatal("host did not release helper listener")
		}
		if err := <-end; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		go func() { end <- cfg.ForwardSibling(t.Context(), "172.19.1.9:80", func(uint32) {}) }()
		cmd = p.next(t, "forward")
		p.send(t, appview.Event{ID: cmd.ID, Done: true, Error: "The local port closed."})
		if err := <-end; err == nil || err.Error() != "The local port closed." {
			t.Fatalf("sibling error leaked the transport: %v", err)
		}
	})
}
