package bridge

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/grpc"
)

// Give the real shell several requests, including a failed cd. The workspace
// must not drift, and even a newline at the end of a name is significant.
func TestBrowseScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the script targets Linux instances")
	}
	root := t.TempDir()
	path := filepath.Join(root, " $HOME; $(touch NO) \\\\n ' ☃\nsecond\r\n")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", browseScript)
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(folderEscapes.Replace(path) + "\n/no/such/folder\n.\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(out), "\x00\x00")
	if len(parts) != 4 || !strings.HasSuffix(parts[0], "+") || !strings.HasSuffix(parts[1], "!") || !strings.HasSuffix(parts[2], "+") || parts[3] != "" {
		t.Fatalf("unexpected responses %q", out)
	}
	child, err := parseDirectory(strings.TrimSuffix(parts[0], "+"))
	if err != nil || child.Workspace != root || child.Dir != path || len(child.Entries) != 0 {
		t.Fatalf("child %+v, %v", child, err)
	}
	parent, err := parseDirectory(strings.TrimSuffix(parts[2], "+"))
	if err != nil || parent.Workspace != root || parent.Dir != root || len(parent.Entries) != 1 || parent.Entries[0].Name != filepath.Base(path) {
		t.Fatalf("parent %+v, %v", parent, err)
	}
}

// A two-way exec returning a new reply per line, split across gRPC frames.
type folderService struct {
	fleetgrpc.FleetServiceClient
	streams []*testFolderStream
}

func (s *folderService) Exec(ctx context.Context, _ ...grpc.CallOption) (fleetgrpc.FleetService_ExecClient, error) {
	r := &testFolderStream{ctx: ctx}
	s.streams = append(s.streams, r)
	return r, nil
}

type testFolderStream struct {
	fleetgrpc.FleetService_ExecClient
	ctx   context.Context
	start *fleetgrpc.ExecStart
	reply string
	dead  bool
	stall bool
}

func (r *testFolderStream) Send(in *fleetgrpc.ExecIn) error {
	if r.dead {
		return io.EOF
	}
	if start := in.GetStart(); start != nil {
		r.start = start
		return nil
	}
	if r.start == nil || r.reply != "" || !strings.HasSuffix(string(in.GetStdin()), "\n") {
		return errors.New("unexpected input")
	}
	dir := strings.TrimSuffix(string(in.GetStdin()), "\n")
	r.reply = "/ws\x00" + dir + "\x00+\x00\x00"
	return nil
}

func (r *testFolderStream) Recv() (*fleetgrpc.ExecOut, error) {
	if r.stall {
		<-r.ctx.Done()
		return nil, r.ctx.Err()
	}
	if r.reply == "" {
		return nil, io.EOF
	}
	chunk := []byte(r.reply[:1])
	r.reply = r.reply[1:]
	return &fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: chunk}}, nil
}

func TestFolderStreamLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, closeWindow := context.WithCancel(t.Context())
		defer closeWindow()
		s := &Session{ctx: ctx}
		client := &folderService{}
		f := fileBrowser{fileTarget{instanceRef{"fleet", "one"}, 1, "original"}, client}
		list := func(path string, want int) {
			t.Helper()
			call, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			got, err := s.listFolder(call, f, path)
			if err != nil || got.Dir != path || len(client.streams) != want {
				t.Fatalf("list %q: got %+v, %v, %d execs, want %d", path, got, err, len(client.streams), want)
			}
		}
		list("/ws", 1)
		first := client.streams[0]
		if !first.start.GetQuiet() || first.start.GetTty() || first.start.GetInstance() != "one" {
			t.Fatal("expected a quiet non-TTY exec for one")
		}
		list("/ws/src", 1)
		f.ContainerID = "replaced"
		list("/ws", 2)
		if first.ctx.Err() == nil {
			t.Fatal("replaced instance still has a reader")
		}
		f.Gen++
		list("/ws", 3)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if client.streams[2].ctx.Err() == nil {
			t.Fatal("idle reader outlived its timer")
		}
		list("/ws", 4)
		client.streams[3].dead = true
		list("/ws/src", 5)
		list("/ws", 5)
		client.streams[4].stall = true
		call, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if _, err := s.listFolder(call, f, "/slow"); !errors.Is(err, context.DeadlineExceeded) || len(client.streams) != 5 {
			t.Fatalf("timed-out call retried or returned the wrong error: %v", err)
		}
		list("/ws", 6)
		closeWindow()
		if client.streams[5].ctx.Err() == nil {
			t.Fatal("reader outlived its renderer")
		}
	})
}
