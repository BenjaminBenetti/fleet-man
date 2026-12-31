package devcontainer

import (
	"context"
	"os/exec"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
)

// This is a staging handle only, not a change to the session identity used
// for ordinary provisioning. CopyFile still transfers as the session user.
// The installer creates a new root-owned inode and verifies its checksum.
type applicationInstaller struct {
	*DevcontainerBackend
	ctx context.Context
	id  string
}

func (b applicationInstaller) ExecCommand(_ string, command []string) *backend.Cmd {
	args := []string{"exec", "-i", "-u", "0", b.id, "/usr/bin/env", "-i", "HOME=/root", "PATH=/usr/bin:/bin"}
	return backend.NewCmd(exec.CommandContext(b.ctx, "docker", append(args, command...)...), nil)
}

func (b applicationInstaller) ExecCommandQuiet(dir string, command []string) *backend.Cmd {
	return b.ExecCommand(dir, command)
}

// ApplicationRootCommand is the socket-permission retry only. Its command
// is fixed and may never come from a viewer, the workspace or a user install.
func (b *DevcontainerBackend) ApplicationRootCommand(ctx context.Context, containerID string, repair bool) (*exec.Cmd, error) {
	root := applicationInstaller{b, ctx, containerID}
	if err := fleetlaunch.EnsureRootApplication(root, b.workspaceDir, repair); err != nil {
		return nil, err
	}
	args := []string{"exec", "-i", "-u", "0", containerID}
	return exec.Command("docker", append(args, fleetlaunch.RootApplicationArgv()...)...), nil
}
