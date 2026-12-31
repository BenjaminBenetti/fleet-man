package server

import (
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"google.golang.org/protobuf/proto"
)

func TestDesktopCapture(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe backend.AllSessions
		valid bool
		count int
	}{
		{"transport failure", backend.AllSessions{}, false, 0},
		{"helper failure", backend.AllSessions{OK: true, ExtraFiles: map[string]string{backend.DesktopListKey: ""}}, false, 0},
		{"missing trailer", backend.AllSessions{OK: true}, false, 0},
		{"empty", backend.AllSessions{OK: true, ExtraFiles: map[string]string{backend.DesktopListKey: "[]"}}, true, 0},
		{"running", backend.AllSessions{OK: true, ExtraFiles: map[string]string{backend.DesktopListKey: `[{"id":"00000000000000000000000000000001","name":"a","environment":"xfce"}]`}}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds, ok := capturedDesktops(tc.probe)
			if ok != tc.valid || len(ds) != tc.count {
				t.Fatalf("desktops=%v, valid=%v", ds, ok)
			}
		})
	}
}

func TestDesktopWatchUpdates(t *testing.T) {
	for _, transition := range []string{"stop", "rebuild", "delete"} {
		t.Run(transition, func(t *testing.T) {
			h := newHub()
			st := &fleetgrpc.State{Fleets: map[string]*fleetgrpc.Fleet{"f": {Instances: []*fleetgrpc.Instance{{
				Name: "i", Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING, ContainerId: proto.String("old"),
			}}}}}
			h.setState(st)
			key := runtimeKey("f", "i")
			r := &fleetgrpc.InstanceRuntime{Fleet: "f", Instance: "i", Sessions: []*fleetgrpc.TmuxSession{{Name: "terminal"}}}
			h.runtime[key] = r
			ds := []*fleetgrpc.DesktopSession{{Name: "desktop"}}
			now := time.Now()
			if !h.mergeDesktops(r, "old", now, ds) || len(r.Desktops) != 1 {
				t.Fatal("live desktop not merged")
			}
			h.desktopRefreshed[key] = now
			if h.mergeDesktops(r, "old", now.Add(-time.Second), nil) || len(r.Desktops) != 1 {
				t.Fatal("an earlier capture undid the last desktop creation")
			}
			next := proto.Clone(st).(*fleetgrpc.State)
			switch transition {
			case "stop":
				next.Fleets["f"].Instances[0].Status = fleetgrpc.InstanceStatus_INSTANCE_STATUS_STOPPED
			case "rebuild":
				next.Fleets["f"].Instances[0].ContainerId = proto.String("new")
			case "delete":
				delete(next.Fleets, "f")
			}
			sub := newSubscriber(true)
			h.addSub(sub)
			h.setState(next)
			_, updates, _, _, _ := sub.drain()
			if len(updates) != 1 || len(updates[0].Desktops) != 0 || len(updates[0].Sessions) != 1 {
				t.Fatalf("wanted just the desktops cleared, got %v", updates)
			}
			if h.mergeDesktops(r, "old", now.Add(time.Second), ds) {
				t.Fatal("a stale capture brought an old desktop back")
			}
			if transition == "rebuild" && !h.mergeDesktops(r, "new", now.Add(2*time.Second), ds) {
				t.Fatal("a capture of the rebuilt instance was rejected")
			}
			if h.mergeDesktops(r, "old", now.Add(3*time.Second), nil) {
				t.Fatal("an empty capture from the old instance was accepted")
			}
			if transition == "stop" {
				h.setState(st)
				if h.mergeDesktops(r, "old", now, ds) {
					t.Fatal("pre-stop desktops reappeared on a restart with the same container ID")
				}
				if !h.mergeDesktops(r, "old", time.Now(), nil) {
					t.Fatal("post-restart capture was rejected")
				}
			}
		})
	}
}
