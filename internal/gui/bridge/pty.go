package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/agent"
	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/execstream"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
	"github.com/creack/pty"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// rejoinExit is the exit code of an attach whose pod was replaced: attaching
// again joins a fresh session in the new pod.
const rejoinExit = 75

var errQuestionEnded = errors.New("the workflow question has ended")

const (
	// pidTimeout bounds waiting for a closed terminal's process to say its id.
	pidTimeout = 3 * time.Second
	// hangUpTimeout bounds ending that process.
	hangUpTimeout = 5 * time.Second
)

// termEnv is what a terminal's program is told about it.
var termEnv = map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}

type ptySize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

func (s ptySize) orDefault() ptySize {
	if s.Cols == 0 || s.Rows == 0 {
		return ptySize{Cols: 80, Rows: 24}
	}
	return s
}

// ptyInput is a control frame to a running terminal.
type ptyInput struct {
	Resize *ptySize `json:"resize"`
	EOF    bool     `json:"eof"`
}

// ptyExit ends a terminal's stream.
type ptyExit struct {
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

type ptyParams struct {
	instanceRef
	// Session is the tmux session to attach; empty is a plain shell, which
	// ends with its terminal.
	Session string `json:"session"`
	// A workflow question attaches only to its original container and pane.
	Pane        string `json:"pane"`
	ContainerID string `json:"containerId"`
	QuestionID  string `json:"questionId"`
	RunID       string `json:"runId"`
	Stage       string `json:"stage"`
	Round       int32  `json:"round"`
	// Command runs in place of a shell.
	Command []string         `json:"command"`
	Target  *instanceVersion `json:"target"`
	Size    ptySize          `json:"size"`
	// Images lets the programs of the session draw images in the terminal.
	Images bool `json:"images"`
}

// ptyAttach runs a terminal in an instance.
func (b *Bridge) ptyAttach(c *Call, raw json.RawMessage) error {
	var p ptyParams
	if err := bind(raw, &p); err != nil {
		return err
	}
	if err := b.link.checkInstance(p.Target, p.instanceRef); err != nil {
		return err
	}
	b.terminals.Add(1)
	defer b.terminals.Add(-1)
	size := p.Size.orDefault()
	hangUps := b.hangUps(p.instanceRef)
	remote, isRemote := fleetclient.CurrentRemote()
	for {
		argv, err := b.shellArgv(c.ctx, p, size)
		if errors.Is(err, errQuestionEnded) {
			return c.Emit(map[string]any{"exit": ptyExit{Code: 74}})
		}
		if err != nil {
			return err
		}
		c.pid = &pidScanner{}
		var exit ptyExit
		if isRemote {
			exit, err = b.runRemotePTY(c, p, argv, &size)
		} else {
			exit, err = b.runResolvedPTY(c, p, argv, &size)
		}
		if err != nil {
			// A remote terminal ends with its connection, too, such as by a
			// switch to another daemon.
			if pid := c.pid.found(); pid != "" && hangUps && (c.ctx.Err() != nil || isRemote) {
				b.hangUp(remote, isRemote, p.instanceRef, pid)
			}
			return err
		}
		if exit.Code == rejoinExit && c.ctx.Err() == nil {
			continue
		}
		return c.Emit(map[string]any{"exit": exit})
	}
}

func (b *Bridge) questionContainer(p ptyParams) bool {
	for _, inst := range fleetNamed(b.link.lastState(), p.Fleet).GetInstances() {
		if inst.GetName() == p.Instance {
			return inst.GetStatus() == fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING &&
				p.ContainerID != "" && inst.GetContainerId() == p.ContainerID &&
				p.RunID != "" && inst.GetWorkflowRun() == p.RunID
		}
	}
	return false
}

func (b *Bridge) shellArgv(ctx context.Context, p ptyParams, size ptySize) ([]string, error) {
	var guard string
	if p.QuestionID != "" {
		guard = b.questionGuard(ctx, p)
		if guard == "" {
			return nil, errQuestionEnded
		}
	} else if len(p.Command) > 0 {
		return announced(p.Command), nil
	}
	cfg, err := b.svc.currentConfig(ctx)
	if err != nil {
		return nil, err
	}
	conf := protoconv.ConfigFromProto(cfg, configutil.DefaultConfig())
	if guard != "" {
		return announced(tui.ShellCommandForGUIPane(conf, p.Session, p.Pane, guard, int(size.Cols), int(size.Rows), p.Images)), nil
	}
	if p.Session == "" {
		return announced(tui.FreshShellCommand(conf)), nil
	}
	return announced(tui.ShellCommandForGUISession(conf, p.Session, int(size.Cols), int(size.Rows), p.Images)), nil
}

// Opening a saved panel or reconnecting it starts a fresh attach. Resolve its
// episode against the journal again, then guard the pane within the terminal.
func (b *Bridge) questionGuard(ctx context.Context, p ptyParams) string {
	id := b.questionSources.CanonicalID(p.QuestionID)
	if id == "" || p.Stage == "" || p.Round < 1 || p.Session == "" || p.Pane == "" || !b.questionContainer(p) {
		return ""
	}
	req := &fleetgrpc.ResolveWorkflowQuestionRequest{Fleet: p.Fleet, RunId: p.RunID, Stage: p.Stage, Round: p.Round, QuestionId: id}
	var target *fleetgrpc.ResolveWorkflowQuestionReply
	gen := b.link.generation()
	err := b.link.call(ctx, execResolveTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) (err error) {
		target, err = svc.ResolveWorkflowQuestion(ctx, req)
		return err
	})
	if err != nil || b.link.generation() != gen || target.GetInstance() != p.Instance || target.GetContainerId() != p.ContainerID ||
		target.GetSession() != p.Session || target.GetPane() != p.Pane {
		return ""
	}
	return b.questionSources.TargetScript(target.GetSession(), target.GetPane(), id)
}

// announced makes a command say its process id first, in an escape sequence
// terminals ignore. A container runtime does not stop what it ran in a
// container when its client goes away, so closing a terminal takes the id.
func announced(argv []string) []string {
	var script string
	if len(argv) == 3 && argv[0] == "sh" && argv[1] == "-c" {
		script = argv[2]
	} else {
		words := make([]string, len(argv))
		for i, w := range argv {
			words[i] = shellquote.CommandWord(w)
		}
		script = "exec " + strings.Join(words, " ")
	}
	return []string{"sh", "-c", `printf '\033]5379;fleet-pid=%s\007' "$$"; ` + script}
}

const pidSequence = "\x1b]5379;fleet-pid="

// pidScanner finds the announced process id in the first output of a terminal.
type pidScanner struct {
	mu   sync.Mutex
	head []byte
	pid  string
	done bool
}

func (s *pidScanner) scan(p []byte) {
	const limit = 8 << 10
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.head = append(s.head, p[:min(len(p), limit)]...)
	if _, rest, ok := bytes.Cut(s.head, []byte(pidSequence)); ok {
		if pid, _, ended := bytes.Cut(rest, []byte("\x07")); ended {
			s.done = true
			if n, err := strconv.Atoi(string(pid)); err == nil && n > 1 {
				s.pid = strconv.Itoa(n)
			}
		}
	}
	if s.done || len(s.head) >= limit {
		s.done, s.head = true, nil
	}
}

func (s *pidScanner) found() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pid
}

// titleScanner keeps the title a terminal's program last gave it (OSC 0 and 2).
type titleScanner struct {
	mu    sync.Mutex
	rest  []byte // the start of a sequence whose end is still to come
	title string
}

func (s *titleScanner) scan(p []byte) {
	const limit = 4 << 10
	s.mu.Lock()
	defer s.mu.Unlock()
	p = append(s.rest, p...)
	s.rest = nil
	for {
		at := bytes.Index(p, []byte("\x1b]"))
		if at < 0 {
			if bytes.HasSuffix(p, []byte("\x1b")) {
				s.rest = []byte("\x1b")
			}
			return
		}
		p = p[at:]
		// It ends with BEL or ESC \; any other ESC breaks it off.
		end := bytes.IndexAny(p[2:], "\x07\x1b")
		if end < 0 || (p[2+end] == 0x1b && len(p) == end+3) {
			if len(p) <= limit {
				s.rest = bytes.Clone(p)
			}
			return
		}
		body := p[2 : 2+end]
		if p[2+end] == 0x07 || p[3+end] == '\\' {
			if kind, title, ok := bytes.Cut(body, []byte(";")); ok && (string(kind) == "0" || string(kind) == "2") {
				s.title = string(title)
			}
		}
		p = p[2+end:]
	}
}

func (s *titleScanner) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.title
}

// wait gives a process that has only just been started a moment to say its id.
func (s *pidScanner) wait() {
	for end := time.Now().Add(pidTimeout); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		done := s.done
		s.mu.Unlock()
		if done {
			return
		}
	}
}

// hangUps reports whether an instance's processes outlive their terminal; ssh
// ends them with its connection.
func (b *Bridge) hangUps(ref instanceRef) bool {
	for _, i := range fleetNamed(b.link.lastState(), ref.Fleet).GetInstances() {
		if i.GetName() == ref.Instance {
			return i.GetBackend() == fleetgrpc.BackendType_BACKEND_TYPE_DEVCONTAINER ||
				i.GetBackend() == fleetgrpc.BackendType_BACKEND_TYPE_KUBERNETES
		}
	}
	return false
}

// hangUp ends the process of a terminal that was closed: a tmux client
// detaches, a plain shell exits. It goes to the daemon the terminal ran
// through; the GUI may be on another one by now.
func (b *Bridge) hangUp(remote fleetclient.Remote, isRemote bool, ref instanceRef, pid string) {
	b.terminals.Add(1)
	go func() {
		defer b.terminals.Add(-1)
		// Not the terminal's context, nor the bridge's: both are over.
		ctx, cancel := context.WithTimeout(context.Background(), hangUpTimeout)
		defer cancel()
		var conn *fleetclient.Conn
		var err error
		if isRemote {
			conn, err = fleetclient.DialRemote(ctx, remote)
		} else {
			conn, err = fleetclient.DialLocal(ctx)
		}
		if err == nil {
			_, _, err = execstream.Output(ctx, conn.Service(), ref.Fleet, ref.Instance, []string{"sh", "-c", "kill -HUP " + pid + " 2>/dev/null"})
			_ = conn.Close()
		}
		if err != nil {
			b.logf("gui: hang up a terminal of %s: %v", ref.key(), err)
		}
	}()
}

// runResolvedPTY runs the argv a local daemon resolves on this machine, as the
// TUI's panes do: the terminal outlives a daemon restart.
func (b *Bridge) runResolvedPTY(c *Call, p ptyParams, argv []string, size *ptySize) (ptyExit, error) {
	ref := p.instanceRef
	var reply *fleetgrpc.ResolveExecCommandReply
	err := b.link.call(c.ctx, execResolveTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) (err error) {
		if err := b.link.checkInstance(p.Target, ref); err != nil {
			return err
		}
		reply, err = svc.ResolveExecCommand(ctx, &fleetgrpc.ResolveExecCommandRequest{
			Fleet: ref.Fleet, Instance: ref.Instance, Argv: argv, Attach: true,
		})
		return err
	})
	if err != nil {
		return ptyExit{}, err
	}
	if err := b.link.checkInstance(p.Target, ref); err != nil {
		return ptyExit{}, err
	}
	if len(reply.GetArgv()) == 0 {
		return ptyExit{}, fmt.Errorf("server returned no exec command for %s", ref.key())
	}
	cmd := exec.Command(reply.GetArgv()[0], reply.GetArgv()[1:]...)
	cmd.Env = os.Environ()
	for k, v := range reply.GetEnv() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return runLocalPTY(c, cmd, size, nil)
}

// runLocalPTY runs cmd in a pseudo-terminal of this machine until it exits or
// the renderer drops it. started, when there is one, is told its process id.
func runLocalPTY(c *Call, cmd *exec.Cmd, size *ptySize, started func(pid int)) (ptyExit, error) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	for k, v := range termEnv {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	// Inside a tmux of the user's the GUI's own terminals are not.
	cmd.Env = append(cmd.Env, "TMUX=", "TMUX_PANE=")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: size.Cols, Rows: size.Rows})
	if err != nil {
		return ptyExit{}, err
	}
	defer f.Close()
	if started != nil {
		started(cmd.Process.Pid)
	}

	read := make(chan error, 1)
	go func() {
		_, err := io.CopyBuffer(ptyOutput{c}, f, make([]byte, 64<<10))
		read <- err
	}()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case data := <-c.data.out:
				if _, err := f.Write(data); err != nil {
					return
				}
			case raw := <-c.in.out:
				var in ptyInput
				if json.Unmarshal(raw, &in) != nil {
					continue
				}
				if in.Resize != nil && in.Resize.Cols > 0 && in.Resize.Rows > 0 {
					*size = *in.Resize
					_ = pty.Setsize(f, &pty.Winsize{Cols: size.Cols, Rows: size.Rows})
				}
			}
		}
	}()

	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err = <-waited:
	case <-c.ctx.Done():
		if c.pid != nil {
			c.pid.wait()
		}
		// A hangup lets a client inside detach; its session keeps running.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waited
		}
		return ptyExit{}, c.ctx.Err()
	}
	// What the program wrote last is still in the terminal's buffer.
	select {
	case <-read:
	case <-time.After(500 * time.Millisecond):
	}
	return exitOf(err), nil
}

// ptyOutput is a call's output as a plain writer.
type ptyOutput struct{ c *Call }

func (o ptyOutput) Write(p []byte) (int, error) {
	if o.c.pid != nil {
		o.c.pid.scan(p)
	}
	if o.c.title != nil {
		o.c.title.scan(p)
	}
	if o.c.ctx.Err() != nil {
		return len(p), nil // closed; what is left to learn is the process id
	}
	return o.c.Write(p)
}

func exitOf(err error) ptyExit {
	if err == nil {
		return ptyExit{}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ptyExit{Code: ee.ExitCode()}
	}
	return ptyExit{Code: -1, Error: err.Error()}
}

// runRemotePTY runs argv through the Exec stream: a remote daemon's argv means
// nothing on this machine.
func (b *Bridge) runRemotePTY(c *Call, p ptyParams, argv []string, size *ptySize) (ptyExit, error) {
	svc, err := b.link.service(c.ctx)
	if err != nil {
		return ptyExit{}, err
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.ctx))
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
		case <-c.ctx.Done():
			c.pid.wait()
			cancel()
		}
	}()
	stream, err := svc.Exec(ctx)
	if err != nil {
		return ptyExit{}, err
	}
	if err := b.link.checkInstance(p.Target, p.instanceRef); err != nil {
		return ptyExit{}, err
	}
	start := &fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Start{Start: &fleetgrpc.ExecStart{
		Fleet: p.Fleet, Instance: p.Instance, Argv: argv, Tty: true, Env: termEnv,
	}}}
	if err := stream.Send(start); err != nil && !errors.Is(err, io.EOF) {
		return ptyExit{}, err
	}
	resize := func(s ptySize) error {
		return stream.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Resize{Resize: &fleetgrpc.ExecResize{
			Rows: uint32(s.Rows), Cols: uint32(s.Cols),
		}}})
	}
	_ = resize(*size)

	// One sender per stream: input and resizes go out from this goroutine.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-c.data.out:
				if err := stream.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Stdin{Stdin: data}}); err != nil {
					return
				}
			case raw := <-c.in.out:
				var in ptyInput
				if json.Unmarshal(raw, &in) != nil || in.Resize == nil || in.Resize.Cols == 0 || in.Resize.Rows == 0 {
					continue
				}
				*size = *in.Resize
				if err := resize(*size); err != nil {
					return
				}
			}
		}
	}()
	for {
		out, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return ptyExit{Code: -1, Error: "the connection to the instance ended"}, nil
			}
			if status.Code(err) == codes.Unimplemented {
				return ptyExit{}, errors.New("remote daemon does not support streaming exec — upgrade fleetd")
			}
			return ptyExit{}, err
		}
		switch m := out.GetMsg().(type) {
		case *fleetgrpc.ExecOut_Stdout:
			if _, err := (ptyOutput{c}).Write(m.Stdout); err != nil {
				return ptyExit{}, err
			}
		case *fleetgrpc.ExecOut_Stderr:
			if _, err := c.Write(m.Stderr); err != nil {
				return ptyExit{}, err
			}
		case *fleetgrpc.ExecOut_Exit:
			return ptyExit{Code: int(m.Exit.GetCode()), Error: m.Exit.GetError()}, nil
		}
	}
}

// localCommands are the commands of this machine the GUI runs in a terminal.
// The renderer names one; it cannot run anything else.
var localCommands = map[string]func(b *Bridge, ctx context.Context, arg string) (*exec.Cmd, error){
	"doctor":         func(*Bridge, context.Context, string) (*exec.Cmd, error) { return doctorCommand() },
	"dotfiles-agent": func(*Bridge, context.Context, string) (*exec.Cmd, error) { return dotfilesAgentCommand() },
	"setup-agent":    func(_ *Bridge, _ context.Context, url string) (*exec.Cmd, error) { return setupAgentCommand(url) },
	"update": func(*Bridge, context.Context, string) (*exec.Cmd, error) {
		return exec.Command("sh", "-c", tui.UpdateScript), nil
	},
	"gh-auth": func(*Bridge, context.Context, string) (*exec.Cmd, error) {
		return exec.Command("gh", "auth", "login", "-h", "github.com", "-s", "codespace"), nil
	},
	"daemon-log": func(_ *Bridge, _ context.Context, level string) (*exec.Cmd, error) {
		return tui.DaemonLogCommand(level), nil
	},
	"agent": func(b *Bridge, _ context.Context, arg string) (*exec.Cmd, error) { return agentCommand(b, arg) },
	"kube-login-here": func(b *Bridge, ctx context.Context, body string) (*exec.Cmd, error) {
		return b.kubeLoginCommand(ctx, body)
	},
	// deps-install runs the install deps.install left for a terminal.
	"deps-install": func(b *Bridge, _ context.Context, id string) (*exec.Cmd, error) { return b.takeInstall(id) },
}

// ptyLocal runs one of localCommands.
func (b *Bridge) ptyLocal(c *Call, raw json.RawMessage) error {
	var p struct {
		Kind string  `json:"kind"`
		Arg  string  `json:"arg"`
		Size ptySize `json:"size"`
	}
	if err := bind(raw, &p); err != nil {
		return err
	}
	build, ok := localCommands[p.Kind]
	if !ok {
		return fmt.Errorf("unknown command %q", p.Kind)
	}
	cmd, err := build(b, c.ctx, p.Arg)
	if err != nil {
		return err
	}
	// The command builders aim at this process's terminal; it has none.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	size := p.Size.orDefault()
	var started func(int)
	unfollow := func() {}
	if p.Kind == "agent" {
		ctx, cancel := context.WithCancel(c.ctx)
		var following sync.WaitGroup
		unfollow = func() { cancel(); following.Wait() }
		since := time.Now()
		c.title = &titleScanner{}
		started = func(pid int) {
			following.Go(func() { followSession(ctx, c, cmd.Args[0], pid, since) })
		}
	}
	exit, err := runLocalPTY(c, cmd, &size, started)
	unfollow() // its exit is the last a call tells
	if err != nil {
		return err
	}
	return c.Emit(map[string]any{"exit": exit})
}

// sessionInterval is how often a running agent's conversation is looked up.
var sessionInterval = 2 * time.Second

// followSession tells the renderer which conversation an agent is in, at first
// and whenever it is another one: /clear, /new and /resume leave the one it started
// with. The renderer keeps it with the tab, to resume it from.
func followSession(ctx context.Context, c *Call, binary string, pid int, since time.Time) {
	t := time.NewTicker(sessionInterval)
	defer t.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		id := agent.CurrentSession(binary, agent.Process{PID: pid, Since: since, Title: c.title.last()})
		if id == "" || id == last {
			continue
		}
		if c.Emit(map[string]any{"session": id}) != nil {
			return
		}
		last = id
	}
}
