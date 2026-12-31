package devcontainer

import (
	"context"
	"io"
	"os/exec"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
)

// ForApplication pins the observer and its installer to the recorded
// container. A workspace lookup alone can enter a replacement container
// while the observer is still using the old id to scope a shared engine.
func (b *DevcontainerBackend) ForApplication(ctx context.Context, id string) backend.Backend {
	return applicationBackend{DevcontainerBackend: b, ctx: ctx, id: id}
}

type applicationBackend struct {
	*DevcontainerBackend
	ctx  context.Context
	id   string
	root bool
}

func (b applicationBackend) ExecCommand(dir string, command []string) *backend.Cmd {
	if !b.root {
		args := execArgs(dir, nil)
		args = append(args, "--container-id", b.id)
		return backend.NewCmd(exec.CommandContext(b.ctx, "devcontainer", append(args, command...)...), nil)
	}
	args := []string{"exec", "-i", "-u", "0", b.id, "/usr/bin/env", "-i", "HOME=/root", "PATH=/usr/bin:/bin"}
	return backend.NewCmd(exec.CommandContext(b.ctx, "docker", append(args, command...)...), nil)
}

func (b applicationBackend) ExecCommandQuiet(dir string, command []string) *backend.Cmd {
	return b.ExecCommand(dir, command)
}

func (b applicationBackend) CopyFile(dir string, src io.Reader, path string, mode int) error {
	// Even the root installer transfers as the session user. The installer
	// creates a new root-owned inode and verifies its checksum.
	b.root = false
	return copyFile(b.ExecCommand(dir, backend.StreamWriteScript(path, mode)), src, path)
}

// ApplicationRootCommand is the socket-permission retry only. Its command
// is fixed and may never come from a viewer, the workspace or a user install.
func (b *DevcontainerBackend) ApplicationRootCommand(ctx context.Context, containerID string, repair bool) (*exec.Cmd, error) {
	root := applicationBackend{DevcontainerBackend: b, ctx: ctx, id: containerID, root: true}
	if err := fleetlaunch.EnsureRootApplication(root, b.workspaceDir, repair); err != nil {
		return nil, err
	}
	args := []string{"exec", "-i", "-u", "0", containerID}
	return exec.Command("docker", append(args, fleetlaunch.RootApplicationArgv()...)...), nil
}
