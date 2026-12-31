package server

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backendutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
)

type applicationLaunch struct {
	fleet  string // local background exec only
	home   bool
	staged bool
	socket string // only on the privileged socket retry
}

func applicationBackend(ctx context.Context, inst *fleet.Instance) backend.Backend {
	b := backendutil.NewForInstance(inst, false)
	if d, ok := b.(interface {
		ForApplication(context.Context, string) backend.Backend
	}); ok {
		return d.ForApplication(ctx, inst.ContainerID)
	}
	return b
}

func stageApplication(ctx context.Context, inst *fleet.Instance) (bool, error) {
	b := applicationBackend(ctx, inst)
	_, err := fleetlaunch.EnsureFresh(b, inst.WorkspaceDir, nil)
	if err == nil || inst.Backend == fleet.BackendKubernetes || ctx.Err() != nil {
		return false, err
	}
	return true, fleetlaunch.StageUserBinary(ctx, b, inst.WorkspaceDir)
}

func (launch applicationLaunch) userArgv(args ...string) []string {
	// After repair trust the verified install, even if a different
	// version in the user's home has a more recent timestamp.
	script := fleetlaunch.UserApplicationScript
	if launch.home {
		script = `exec "$HOME/.fleet/bin/fleet" appview "$@"`
	} else if launch.staged {
		return append([]string{fleetlaunch.RemotePath, "appview"}, args...)
	}
	// sh consumes $0 before forwarding the attach arguments.
	return append([]string{"sh", "-c", script, "sh"}, args...)
}

func openApplication(ctx context.Context, inst *fleet.Instance, launch applicationLaunch) (io.ReadWriteCloser, error) {
	b := applicationBackend(ctx, inst)
	if ex, ok := b.(backend.StreamExecer); ok {
		req := backend.ExecRequest{
			Class: backend.ExecClassExec, WorkspaceDir: inst.WorkspaceDir, ContainerID: inst.ContainerID,
			Argv: []string{fleetlaunch.RemotePath, "appview"}, NonResumable: true,
		}
		if launch.socket != "" {
			root, ok := b.(backend.RootExecer)
			if !ok || !root.RootCapable() {
				return nil, errors.New("no root helper")
			}
			req.Class, req.Argv = backend.ExecClassRoot, fleetlaunch.RootApplicationArgv()
		}
		start, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		stream, err := ex.OpenExec(start, req)
		if err != nil {
			return nil, err
		}
		drained := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, stream.Stderr())
			close(drained)
		}()
		return &applicationPipe{stream.Stdout(), stream.Stdin(), func() {
			_ = stream.Close()
			_, _ = stream.Wait()
			<-drained
		}}, nil
	}
	if launch.socket != "" {
		if root, ok := b.(interface {
			ApplicationRootCommand(context.Context, string, bool) (*exec.Cmd, error)
		}); ok {
			cmd, err := root.ApplicationRootCommand(ctx, inst.ContainerID, launch.home)
			if err != nil {
				return nil, err
			}
			return startApplicationPipe(cmd)
		}
		return nil, errors.New("no root helper")
	}
	if launch.fleet != "" && instanceSocketsSupported {
		if c := localApplication(ctx, inst, launch); c != nil {
			return c, nil
		}
	}
	return startApplicationPipe(backend.PipeCommand(b, inst.WorkspaceDir, launch.userArgv()).Cmd)
}

type applicationPipe struct {
	io.Reader
	io.Writer
	reap func()
}

func (p *applicationPipe) Close() error {
	p.reap()
	return nil
}

// Let stdin EOF reach the helper before reaping the transport. A wedged
// devcontainer CLI and its docker exec child must both go on shutdown.
func startApplicationPipe(cmd *exec.Cmd) (io.ReadWriteCloser, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &applicationPipe{output, input, func() {
		_ = input.Close()
		_ = output.Close()
		kill := time.AfterFunc(2*time.Second, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		_ = cmd.Wait()
		kill.Stop()
	}}, nil
}
