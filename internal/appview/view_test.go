package appview

import (
	"bytes"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestViewChunksAndDeltas(t *testing.T) {
	v := NewView(&fleetgrpc.AppSources{Helper: "ready", Engine: "own"})
	var p part
	for i := range 1200 {
		id := fmt.Sprintf("service/%04d", i)
		p.Groups = append(p.Groups, &fleetgrpc.AppGroup{Id: id, Kind: "compose"})
		p.Nodes = append(p.Nodes, &fleetgrpc.AppNode{Id: id, Name: id, Group: id, Reason: strings.Repeat("<", 2000), ExitCode: proto.Int32(0)})
		p.Edges = append(p.Edges, &fleetgrpc.AppEdge{Id: id, From: id, To: "service/0000", Source: "declared"})
	}
	v.include(p)
	client := NewView(nil)
	apply := func(v, prev *View) {
		t.Helper()
		frames := v.Frames(prev)
		if len(frames) < 2 {
			t.Fatal("update was not chunked")
		}
		for i, f := range frames {
			if f.Snapshot != (i == 0 && prev == nil) || f.More != (i < len(frames)-1) {
				t.Fatalf("frame %d: snapshot=%v, more=%v", i, f.Snapshot, f.More)
			}
			data, err := (protojson.MarshalOptions{EmitDefaultValues: true}).Marshal(f)
			if err != nil || len(data) > maxLine || proto.Size(f) > maxLine {
				t.Fatal(len(data), err)
			}
			client.Apply(f)
		}
		if len(v.Frames(client)) != 0 || !maps.Equal(v.Nodes, client.Nodes) {
			t.Fatal("client did not converge")
		}
	}
	apply(v, nil)
	next := v.Clone()
	for k := range next.Groups {
		if k != "service/0000" {
			delete(next.Groups, k)
			delete(next.Nodes, k)
			delete(next.Edges, k)
		}
	}
	next.Nodes["service/0000"] = &fleetgrpc.AppNode{Id: "service/0000", Name: "new"}
	next.Sources = &fleetgrpc.AppSources{Helper: "failed"}
	apply(next, v)
	if v.Nodes["service/0000"].ExitCode == nil {
		t.Fatal("lost explicit zero exit code")
	}
}

func TestBoundedHistoryWire(t *testing.T) {
	h := []byte(`{"Data":"` + strings.Repeat("x", 1<<20) + `"}`)
	var wire bytes.Buffer
	if err := Write(&wire, Event{History: h}); err != nil {
		t.Fatal(err)
	}
	if err := Write(&wire, Event{Pong: true}); err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(wire.Bytes(), []byte{'\n'}) {
		if len(line) >= maxLine {
			t.Fatal(len(line))
		}
	}
	reader := NewReader(&wire)
	var a, b Event
	if reader.Read(&a) != nil || reader.Read(&b) != nil || !bytes.Equal(a.History, h) || !b.Pong {
		t.Fatal("history did not round-trip")
	}
}

func TestAllowedActions(t *testing.T) {
	v := NewView(&fleetgrpc.AppSources{Helper: "ready", Files: []*fleetgrpc.AppComposeFile{{Path: "compose.yaml", CanStart: true}}})
	v.Nodes["a"] = &fleetgrpc.AppNode{Actions: []string{"start", "logs", "shell"}}
	v.Groups["a"] = &fleetgrpc.AppGroup{CanForget: true}
	for _, tt := range []struct {
		action, id string
		ok         bool
	}{
		{"start", "a", true}, {"stop", "a", false}, {"logs", "a", true}, {"shell", "a", false},
		{"start", "another", false}, {"forget", "a", true}, {"forget", "other", false},
		{"start-file", "compose.yaml", true}, {"start-file", "../compose.yaml", false},
	} {
		if v.Allows(tt.action, tt.id) != tt.ok {
			t.Error(tt)
		}
	}
	v.Sources.Helper = "failed"
	if v.Allows("start", "a") {
		t.Fatal("allowed action on stale map")
	}
}

func TestStateTimes(t *testing.T) {
	prev := NewView(nil)
	for i, state := range []string{"starting", "starting", "running", "stopped", "stopped"} {
		v := NewView(nil)
		n := &fleetgrpc.AppNode{Id: "a", Status: state}
		if state == "running" {
			n.Since = proto.Int64(5)
		}
		v.include(part{Nodes: []*fleetgrpc.AppNode{n}})
		v.stateTimes(prev, int64(100+i))
		if got, want := v.Nodes["a"].GetSince(), []int64{100, 100, 5, 103, 103}[i]; got != want {
			t.Errorf("step %d since %d, want %d", i, got, want)
		}
		prev = v
	}
}

func TestCorrectableNodes(t *testing.T) {
	v := NewView(&fleetgrpc.AppSources{Helper: "ready"})
	for _, kind := range []string{"containers", "instance", "compose", "kubernetes"} {
		v.Groups[kind] = &fleetgrpc.AppGroup{Id: kind, Kind: kind}
		v.Nodes[kind] = &fleetgrpc.AppNode{Id: kind, Group: kind, Status: "stopped"}
	}
	v.offerCorrections(nil)
	for id, n := range v.Nodes {
		cmd := Command{Op: "action", Action: "set-kind", Target: id, ActionToken: n.ActionToken}
		if got, want := v.AllowsCommand(cmd), id == "compose" || id == "kubernetes"; got != want {
			t.Errorf("%s allowed=%v", id, got)
		}
		cmd.ActionToken = ""
		if v.AllowsCommand(cmd) {
			t.Errorf("no token on %s", id)
		}
	}
}
