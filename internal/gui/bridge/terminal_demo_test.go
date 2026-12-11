package bridge

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

// The terminal demo is the bridge over a fake daemon whose one instance,
// alpha/box, is this machine: its session terminals are fleet's own tmux
// attach, run here, to the tmux sessions already running here. It is for
// driving the desktop app's terminals from a script (gui/scripts/popout-
// clipboard), and is skipped unless asked for:
//
//	FLEET_GUI_TERM_DEMO           a folder of this user's alone to talk
//	                              through: the bridge's WebSocket address is
//	                              written to ws, and the demo ends when done
//	                              appears; a prefs.json there is the GUI's
//	                              preferences
//	FLEET_GUI_TERM_DEMO_SESSIONS  the demo sessions to expose (box~g1,box~g2)
//
// Of what the bridge asks the instance to run, only the attach to those
// sessions and the few tmux commands of a terminal's life are run; anything
// else is refused. Use a throwaway machine or container all the same.
const (
	envTermDemo         = "FLEET_GUI_TERM_DEMO"
	envTermDemoSessions = "FLEET_GUI_TERM_DEMO_SESSIONS"
)

var hangUpScript = regexp.MustCompile(`^kill -HUP ([0-9]+) 2>/dev/null$`)

// demoExec answers the scripts the bridge runs in the instance: the tmux
// checks, the session list and a closed terminal's hang-up, which goes only to
// a process this one started.
func demoExec(t *testing.T) func(argv []string) (string, int) {
	return func(argv []string) (string, int) {
		if len(argv) != 3 || argv[0] != "sh" || argv[1] != "-c" {
			t.Logf("demo: refused %q", argv)
			return "refused by the terminal demo", 126
		}
		script := argv[2]
		_, missing := exec.LookPath("tmux")
		switch {
		case script == `command -v tmux >/dev/null 2>&1 && echo yes || echo no`:
			if missing != nil {
				return "no\n", 0
			}
			return "yes\n", 0
		case strings.HasPrefix(script, dotfiles.TmuxEnsureInstalled):
			// Nothing is installed: tmux is there, or the demo cannot run.
			if missing != nil {
				return "tmux is missing", 1
			}
			return "", 0
		case script == `tmux list-sessions -F "#{session_name}" 2>/dev/null || true`:
			out, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
			return string(out), 0
		}
		if m := hangUpScript.FindStringSubmatch(script); m != nil {
			pid, _ := strconv.Atoi(m[1])
			if ppidOf(pid) == os.Getpid() {
				_ = syscall.Kill(pid, syscall.SIGHUP)
			}
			return "", 0
		}
		t.Logf("demo: refused %q", script)
		return "refused by the terminal demo", 126
	}
}

// ppidOf is the parent of a process of this machine, or -1.
func ppidOf(pid int) int {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return -1
	}
	// pid (comm) state ppid ...: comm may hold spaces and parentheses.
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(fields) < 2 {
		return -1
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return -1
	}
	return ppid
}

// Only the dimensions come from the requested script. All other inputs to the
// attach command come from the fixture, including its original config.
var demoGeometry = regexp.MustCompile(`stty cols ([1-9][0-9]{0,4}) rows ([1-9][0-9]{0,4}) `)

func demoAttachArgv(argv []string, conf *configutil.Config, sessions []string) []string {
	if len(argv) != 3 {
		return nil
	}
	m := demoGeometry.FindStringSubmatch(argv[2])
	if m == nil {
		return nil
	}
	cols, errC := strconv.ParseUint(m[1], 10, 16)
	rows, errR := strconv.ParseUint(m[2], 10, 16)
	if errC != nil || errR != nil {
		return nil
	}
	for _, s := range sessions {
		if s != "box~g1" && s != "box~g2" {
			continue
		}
		for _, images := range []bool{false, true} {
			want := announced(tui.ShellCommandForGUISession(conf, s, int(cols), int(rows), images))
			if slices.Equal(argv, want) {
				return want
			}
		}
	}
	return nil
}

func demoResolve(cfg *fleetgrpc.Config, sessions []string) func(*fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
	conf := protoconv.ConfigFromProto(cfg, configutil.DefaultConfig())
	return func(req *fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
		if req.GetFleet() == "alpha" && req.GetInstance() == "box" && req.GetAttach() {
			if argv := demoAttachArgv(req.GetArgv(), conf, sessions); argv != nil {
				if _, err := exec.LookPath("tmux"); err == nil {
					return &fleetgrpc.ResolveExecCommandReply{Argv: argv}, nil
				}
			}
		}
		return nil, status.Error(codes.PermissionDenied, "the terminal demo runs only the attach to its own sessions")
	}
}

func TestDemoAttachArgv(t *testing.T) {
	conf := configutil.DefaultConfig()
	sessions := []string{"box~g1"}
	attach := func(session string, cols int, images bool) []string {
		return announced(tui.ShellCommandForGUISession(conf, session, cols, 42, images))
	}
	for _, images := range []bool{false, true} {
		argv := attach("box~g1", 110, images)
		got := demoAttachArgv(argv, conf, sessions)
		if !slices.Equal(got, argv) || &got[0] == &argv[0] {
			t.Fatalf("expected a regenerated attach (images=%t)", images)
		}
	}
	modified := attach("box~g1", 110, false)
	modified[2] += " "
	for name, argv := range map[string][]string{
		"other command":  {"sh", "-c", "true"},
		"changed script": modified,
		"other session":  attach("box~g2", 110, false),
		"oversize":       attach("box~g1", 65536, true),
	} {
		if demoAttachArgv(argv, conf, sessions) != nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestTerminalDemo(t *testing.T) {
	dir := os.Getenv(envTermDemo)
	if dir == "" {
		t.Skipf("set %s to serve the terminal demo", envTermDemo)
	}
	// The bridge's address and token go there.
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("%s must be a folder only its owner can use: %v", envTermDemo, err)
	}
	var sessions []string
	for _, s := range strings.Split(os.Getenv(envTermDemoSessions), ",") {
		if s != "" {
			sessions = append(sessions, s)
		}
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
	d.exec = demoExec(t)
	d.resolveExec = demoResolve(d.config, sessions)
	d.saveLayout = func(*fleetgrpc.SetGroupLayoutRequest) {}
	d.mu.Unlock()
	rt := &fleetgrpc.InstanceRuntime{Fleet: "alpha", Instance: box, LiveStatus: fleetgrpc.LiveContainerStatus_LIVE_CONTAINER_STATUS_RUNNING}
	for _, s := range sessions {
		rt.Sessions = append(rt.Sessions, &fleetgrpc.TmuxSession{Name: s, Windows: 1})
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
