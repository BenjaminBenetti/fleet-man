package bridge

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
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
//	FLEET_GUI_TERM_DEMO_SESSIONS  the tmux sessions box has, comma-separated
//
// Of what the bridge asks the instance to run, only the attach to those
// sessions and the few tmux commands of a terminal's life are run; anything
// else is refused. Use a throwaway machine or container all the same.
const (
	envTermDemo         = "FLEET_GUI_TERM_DEMO"
	envTermDemoSessions = "FLEET_GUI_TERM_DEMO_SESSIONS"
)

// What announced puts before the command it is given.
const announcePrefix = `printf '\033]5379;fleet-pid=%s\007' "$$"; `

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

// demoResolve runs, as it is, fleet's attach to one of the demo's sessions,
// and nothing else.
func demoResolve(t *testing.T, sessions []string) func(*fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
	return func(req *fleetgrpc.ResolveExecCommandRequest) (*fleetgrpc.ResolveExecCommandReply, error) {
		argv := req.GetArgv()
		if req.GetFleet() == "alpha" && req.GetInstance() == "box" && len(argv) == 3 && argv[0] == "sh" && argv[1] == "-c" &&
			strings.HasPrefix(argv[2], announcePrefix) && strings.Contains(argv[2], "exec tmux -u") {
			if _, err := exec.LookPath("tmux"); err == nil {
				for _, s := range sessions {
					if strings.Contains(argv[2], " new-session -A -s "+shellquote.Single(s)+" ") {
						return &fleetgrpc.ResolveExecCommandReply{Argv: argv}, nil
					}
				}
			}
		}
		t.Logf("demo: refused to resolve %q", argv)
		return nil, status.Error(codes.PermissionDenied, "the terminal demo runs only the attach to its own sessions")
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
	d.resolveExec = demoResolve(t, sessions)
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
