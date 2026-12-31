package appview

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

func TestHelperLifetime(t *testing.T) {
	for _, cause := range []string{"lease", "EOF", "write-error", "stalled-write"} {
		t.Run(cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				daemon, helper := net.Pipe()
				defer daemon.Close()
				done := make(chan error, 1)
				go func() { done <- serveHelper(t.Context(), helper, helper, Lease) }()
				if cause == "lease" || cause == "EOF" {
					var e Event
					if err := NewReader(daemon).Read(&e); err != nil || e.Ready != Protocol {
						t.Fatal("no handshake", err)
					}
				}
				switch cause {
				case "lease", "stalled-write":
					time.Sleep(Lease - time.Millisecond)
					synctest.Wait()
					select {
					case <-done:
						t.Fatal("expired early")
					default:
					}
					time.Sleep(time.Millisecond)
				case "write-error", "EOF":
					daemon.Close()
				}
				synctest.Wait()
				select {
				case err := <-done:
					if cause == "write-error" && err == nil {
						t.Error("ignored failed write")
					}
				default:
					t.Fatal("helper did not exit")
				}
			})
		})
	}
}

func TestLogFollowReattachesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	r := newRequests(ctx, &wg)
	v := NewView(&fleetgrpc.AppSources{Helper: "ready"})
	v.Nodes["db"] = &fleetgrpc.AppNode{Id: "db", Actions: []string{"logs"}}
	var lines []*fleetgrpc.AppLogLine
	var ends int
	send := func(e Event) error {
		lines = append(lines, e.Logs.GetLines()...)
		if e.Done {
			ends++
		}
		return nil
	}
	follow := func(key string, ms int64) target {
		return target{Key: key, Logs: func(_ context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			if tail != 200 || !follow {
				t.Error(tail, follow)
			}
			emit(&fleetgrpc.AppLogLine{Time: 1, Text: "first"})
			emit(&fleetgrpc.AppLogLine{Time: ms, Text: key})
			return nil
		}}
	}
	drain := func() {
		t.Helper()
		for {
			select {
			case e := <-r.results:
				if err := r.forward(e, send); err != nil {
					t.Fatal(err)
				}
				if e.event.Done {
					return
				}
			case <-time.After(time.Second):
				t.Fatal("log stream hung")
			}
		}
	}
	handles := map[string]target{"db": follow("old", 2)}
	if err := r.begin(Command{Op: "logs", ID: 42, Target: "db", Follow: true}, v, handles, send); err != nil {
		t.Fatal(err)
	}
	drain()
	if len(lines) != 2 || ends != 0 {
		t.Fatal(lines, ends)
	}
	handles["db"] = follow("new", 3)
	if err := r.reconcile(v, handles, send); err != nil {
		t.Fatal(err)
	}
	drain()
	if len(lines) != 3 || lines[2].Node != "db" || lines[2].Text != "new" {
		t.Fatal(lines)
	}
	delete(v.Nodes, "db")
	if err := r.reconcile(v, handles, send); err != nil || len(r.active) != 0 || ends != 1 {
		t.Fatal(err, ends)
	}
}

func TestLogCancelUnblocksBusyWriter(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	r := newRequests(ctx, &wg)
	started := make(chan struct{})
	stopped := make(chan struct{})
	r.start(Command{Op: "logs", ID: 9}, target{Logs: func(ctx context.Context, _ uint32, _ bool, emit func(*fleetgrpc.AppLogLine)) error {
		defer close(stopped)
		close(started)
		for ctx.Err() == nil {
			emit(&fleetgrpc.AppLogLine{Text: "line"})
		}
		return io.EOF
	}}, 0)
	<-started
	r.stop(9)
	wg.Wait()
	select {
	case <-stopped:
	default:
		t.Fatal("log reader leaked")
	}
}

func TestAllLogsLeavesRoomForControls(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	r := newRequests(ctx, &wg)
	v := NewView(&fleetgrpc.AppSources{Helper: "ready"})
	v.Nodes["web"] = &fleetgrpc.AppNode{Id: "web", Actions: []string{"logs", "stop"}}
	handles := map[string]target{"web": {
		Logs: func(ctx context.Context, _ uint32, _ bool, _ func(*fleetgrpc.AppLogLine)) error {
			<-ctx.Done()
			return ctx.Err()
		},
		Action: func(ctx context.Context, action string) error { return nil },
	}}
	var rejected []uint64
	send := func(e Event) error { rejected = append(rejected, e.ID); return nil }
	for i := range MaxLogStreams + 1 {
		if err := r.begin(Command{Op: "logs", Target: "web", ID: uint64(i + 1), Follow: true}, v, handles, send); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.begin(Command{Op: "action", Action: "stop", Target: "web", ID: MaxRequests}, v, handles, send); err != nil {
		t.Fatal(err)
	}
	if len(r.active) != MaxLogStreams+1 || len(rejected) != 1 || rejected[0] != MaxLogStreams+1 {
		t.Fatalf("%d active, rejected %v", len(r.active), rejected)
	}
	select {
	case result := <-r.results:
		if result.event.ID != MaxRequests || !result.event.Done {
			t.Fatal("action stalled")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("action starved by logs")
	}
}

func TestHelperReadsAcknowledgementsBehindLogRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		daemon, helper := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- serveHelper(t.Context(), helper, helper, Lease) }()
		defer func() { _ = daemon.Close(); <-done }()
		// Leave the first write blocked to simulate a writer waiting on
		// window credit. The observer cannot consume commands until the
		// reader reaches the acknowledgement behind this ordinary burst.
		if err := daemon.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := Write(daemon, Command{Op: "open", Config: &Config{}}); err != nil {
			t.Fatal(err)
		}
		for i := range MaxLogStreams {
			if err := Write(daemon, Command{Op: "logs", ID: uint64(i + 1), Follow: true, Target: "service"}); err != nil {
				t.Fatalf("input stalled at log request %d before the acknowledgement: %v", i+1, err)
			}
		}
		for i := range MaxLogStreams {
			if err := Write(daemon, Command{Op: "cancel", ID: uint64(i + 1)}); err != nil {
				t.Fatal("could not stop log stream", err)
			}
		}
		if err := Write(daemon, Command{Op: "ack", Ack: 1}); err != nil {
			t.Fatal("could not acknowledge output", err)
		}
	})
}
