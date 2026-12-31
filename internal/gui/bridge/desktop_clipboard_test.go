package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"google.golang.org/grpc"
)

// Exercise the bridge WebSocket and the daemon's gRPC stream, including
// fragmentation across the header, a Unicode character and the payload.
func TestDesktopClipboardSessions(t *testing.T) {
	d := startDaemon(t)
	b, addr := startBridge(t)
	c := dial(t, b, addr)
	var starts atomic.Int32
	d.mu.Lock()
	d.execStream = func(start *fleetgrpc.ExecStart, s desktopStream) error {
		starts.Add(1)
		argv := start.GetArgv()
		if start.GetTty() || !start.GetQuiet() || len(argv) != 4 || !slices.Equal(argv, desktop.ClipboardStreamArgs(argv[3])) {
			t.Errorf("unexpected clipboard stream %v", start)
			return errors.New("bad start")
		}
		send := func(msg desktop.ClipboardFrame) error {
			data := msg.Encode()
			for len(data) > 0 {
				n := min(len(data), 3)
				if len(data) > 32 {
					n = min(len(data), 8191)
				}
				if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: data[:n]}}); err != nil {
					return err
				}
				data = data[n:]
			}
			return nil
		}
		if err := send(desktop.ClipboardFrame{Code: desktop.ClipboardHello}); err != nil {
			return err
		}
		selection := argv[3]
		watching := false
		for {
			in, err := s.Recv()
			if err != nil {
				return err
			}
			request, err := desktop.ReadClipboardFrame(bytes.NewReader(in.GetStdin()))
			if err != nil {
				return err
			}
			var reply desktop.ClipboardFrame
			switch request.Code {
			case desktop.ClipboardSet:
				selection = request.Text
			case desktop.ClipboardBeforeCopy:
				watching = true
				reply.Text = selection
			case desktop.ClipboardGet:
				if watching {
					reply.Code, watching = desktop.ClipboardChanged, false
				}
				reply.Text = selection
			default:
				return errors.New("bad command")
			}
			if err := send(reply); err != nil {
				return err
			}
		}
	}
	d.mu.Unlock()
	call := func(id, direction, text, want string) bool {
		t.Helper()
		raw, werr := c.call("desktop.clipboard", map[string]any{
			"fleet": "f", "instance": "i", "id": id, "gen": b.link.generation(), "direction": direction, "text": text,
		})
		var result desktopClipboardResult
		if werr != nil || json.Unmarshal(raw, &result) != nil || result.RFB || result.Text != want {
			t.Fatalf("clipboard %s %s returned %d bytes, want %d, %v", id, direction, len(result.Text), len(want), werr)
		}
		return result.Changed
	}
	a, z := testDesktopID, strings.Repeat("e", 32)
	if call(a, "before-copy", "", a) || call(z, "get", "", z) ||
		!call(a, "get", "", a) || call(a, "get", "", a) {
		t.Fatal("selection change must reach only the next read of the matching desktop")
	}
	other := " \r\nПривет 世界🙂\n"
	call(z, "set", other, "")
	for _, text := range []string{"", "𝛃\n", strings.Repeat("🖥", desktop.MaxClipboardBytes/4), "\n\n"} {
		call(a, "set", text, "")
		call(z, "get", "", other)
		call(a, "get", "", text)
	}
	if starts.Load() != 2 {
		t.Fatalf("%d execs for two desktop sessions", starts.Load())
	}
}

type clipboardService struct {
	fleetgrpc.FleetServiceClient
	streams []*testClipboardStream
}

func (s *clipboardService) Exec(ctx context.Context, _ ...grpc.CallOption) (fleetgrpc.FleetService_ExecClient, error) {
	r := &testClipboardStream{ctx: ctx}
	s.streams = append(s.streams, r)
	return r, nil
}

type testClipboardStream struct {
	fleetgrpc.FleetService_ExecClient
	ctx         context.Context
	response    desktop.ClipboardFrame
	stall, drop bool
	requests    int
}

func (r *testClipboardStream) Context() context.Context { return r.ctx }
func (r *testClipboardStream) Send(in *fleetgrpc.ExecIn) error {
	if in.GetStart() != nil {
		r.response = desktop.ClipboardFrame{Code: desktop.ClipboardHello}
	} else {
		r.requests++
		r.response = desktop.ClipboardFrame{Text: "value"}
	}
	return nil
}

func (r *testClipboardStream) Recv() (*fleetgrpc.ExecOut, error) {
	if r.stall {
		<-r.ctx.Done()
		return nil, r.ctx.Err()
	}
	if r.drop {
		return nil, io.EOF
	}
	return &fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: r.response.Encode()}}, nil
}

func TestDesktopClipboardLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, closeWindow := context.WithCancel(t.Context())
		defer closeWindow()
		s := &Session{ctx: ctx, bridge: &Bridge{link: &link{}}}
		svc := &clipboardService{}
		target := clipboardTarget{id: testDesktopID}
		get := func() {
			t.Helper()
			if reply, err := s.transferClipboard(ctx, svc, target, "get", ""); err != nil || reply.Text != "value" {
				t.Fatalf("get = %v, %v", reply, err)
			}
		}
		get()
		failed := svc.streams[0]
		failed.drop = true
		if _, err := s.transferClipboard(ctx, svc, target, "set", "paste once"); err == nil || len(svc.streams) != 1 || failed.requests != 2 || failed.ctx.Err() == nil {
			t.Fatal("a dropped paste reply must close the connection without retrying")
		}
		get()
		stream := svc.streams[1]
		stream.stall = true
		short, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if _, err := s.transferClipboard(short, svc, target, "get", ""); err == nil || stream.ctx.Err() == nil {
			t.Fatal("a stalled helper outlived its request")
		}
		get()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(s.clipboards) != 0 || svc.streams[2].ctx.Err() == nil {
			t.Fatal("idle helper did not expire")
		}
		get()
		closeWindow()
		if svc.streams[3].ctx.Err() == nil {
			t.Fatal("helper outlived its renderer")
		}
	})
}

func TestDesktopClipboardConcurrentSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Session{ctx: t.Context(), bridge: &Bridge{link: &link{}}}
		svc := &clipboardService{}
		a := clipboardTarget{id: testDesktopID}
		b := clipboardTarget{id: strings.Repeat("f", 32)}
		if _, err := s.transferClipboard(t.Context(), svc, a, "get", ""); err != nil {
			t.Fatal(err)
		}
		// Stall one desktop in a paste. Its next operation should queue
		// while the other desktop continues using its own stream.
		blocked := svc.streams[0]
		blocked.stall = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := s.transferClipboard(ctx, svc, a, "set", "first")
			done <- err
		}()
		synctest.Wait()
		if _, err := s.transferClipboard(t.Context(), svc, b, "get", ""); err != nil {
			t.Fatal(err)
		}
		queued, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if _, err := s.transferClipboard(queued, svc, a, "set", "expired"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("queued paste error = %v", err)
		}
		if len(svc.streams) != 2 || blocked.requests != 2 || svc.streams[1].requests != 1 || blocked.ctx.Err() != nil {
			t.Fatal("queued paste affected another request")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked paste error = %v", err)
		}
		s.bridge.link.mu.Lock()
		s.bridge.link.gen++
		s.bridge.link.mu.Unlock()
		if _, err := s.transferClipboard(t.Context(), svc, b, "set", "stale"); err == nil || svc.streams[1].requests != 1 {
			t.Fatal("stale paste sent after switching fleets")
		}
	})
}

func TestDesktopClipboardBrokenGreeting(t *testing.T) {
	d := startDaemon(t)
	var calls atomic.Int32
	d.mu.Lock()
	d.execStream = func(start *fleetgrpc.ExecStart, s desktopStream) error {
		calls.Add(1)
		// A lost connection is not a legacy helper rejecting the command.
		return nil
	}
	d.mu.Unlock()
	b, addr := startBridge(t)
	c := dial(t, b, addr)
	_, err := c.call("desktop.clipboard", map[string]any{
		"fleet": "f", "instance": "i", "id": testDesktopID,
		"gen": b.link.generation(), "direction": "set", "text": "never replay",
	})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("broken greeting gave error %v, %d calls", err, calls.Load())
	}
}
