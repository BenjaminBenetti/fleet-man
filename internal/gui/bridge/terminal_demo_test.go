package bridge

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// The terminal demo is the bridge over a fake daemon whose one instance,
// alpha/box, runs on this machine: its terminals are fleet's own tmux attach,
// run here, to the tmux sessions already running here. It is for driving the
// desktop app's terminals from a script (gui/scripts/popout-clipboard), and is
// skipped unless asked for:
//
//	FLEET_GUI_TERM_DEMO           a folder to talk through: the bridge's
//	                              WebSocket address is written to ws, and the
//	                              demo ends when done appears; a prefs.json
//	                              there is the GUI's preferences
//	FLEET_GUI_TERM_DEMO_SESSIONS  the tmux sessions box has, comma-separated
//
// Use a throwaway machine or container: the terminals run here, for real.
const (
	envTermDemo         = "FLEET_GUI_TERM_DEMO"
	envTermDemoSessions = "FLEET_GUI_TERM_DEMO_SESSIONS"
)

// ResolveExecCommand runs an instance's command as it is: the demo's instance
// is this machine.
func (d *fakeDaemon) ResolveExecCommand(_ context.Context, req *fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
	return &fleetgrpc.ResolveExecCommandReply{Argv: req.GetArgv()}, nil
}

// SetGroupLayout takes the layout a panel saves, and keeps nothing.
func (d *fakeDaemon) SetGroupLayout(context.Context, *fleetgrpc.SetGroupLayoutRequest) (*fleetgrpc.MutationReply, error) {
	return &fleetgrpc.MutationReply{}, nil
}

func TestTerminalDemo(t *testing.T) {
	dir := os.Getenv(envTermDemo)
	if dir == "" {
		t.Skipf("set %s to serve the terminal demo", envTermDemo)
	}
	d := startDaemon(t)
	if prefs, err := os.ReadFile(filepath.Join(dir, "prefs.json")); err == nil {
		if err := os.MkdirAll(filepath.Dir(prefsPath()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prefsPath(), prefs, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	running := fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING
	box := "box"
	d.mu.Lock()
	d.state.Fleets["alpha"].Instances = []*fleetgrpc.Instance{{Name: box, Status: running, ContainerId: &box, Backend: fleetgrpc.BackendType_BACKEND_TYPE_DEVCONTAINER}}
	d.exec = func(argv []string) (string, int) {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			return string(out), ee.ExitCode()
		}
		if err != nil {
			return err.Error(), 127
		}
		return string(out), 0
	}
	d.mu.Unlock()
	rt := &fleetgrpc.InstanceRuntime{Fleet: "alpha", Instance: box, LiveStatus: fleetgrpc.LiveContainerStatus_LIVE_CONTAINER_STATUS_RUNNING}
	for _, s := range strings.Split(os.Getenv(envTermDemoSessions), ",") {
		if s != "" {
			rt.Sessions = append(rt.Sessions, &fleetgrpc.TmuxSession{Name: s, Windows: 1})
		}
	}
	d.events <- &fleetgrpc.Event{Kind: &fleetgrpc.Event_RuntimeChanged{RuntimeChanged: &fleetgrpc.RuntimeChanged{Runtime: []*fleetgrpc.InstanceRuntime{rt}}}}

	b, bridgeURL := startBridge(t)
	ws := "ws" + strings.TrimPrefix(bridgeURL, "http") + "/ws?token=" + url.QueryEscape(b.Token())
	if err := os.WriteFile(filepath.Join(dir, "ws"), []byte(ws), 0o600); err != nil {
		t.Fatal(err)
	}
	done := filepath.Join(dir, "done")
	for end := time.Now().Add(15 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(done); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("no done after 15 minutes")
		}
	}
}
