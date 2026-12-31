package fleetlaunch

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/backend/kubernetes/binstore"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
)

// StageUserBinary installs a verified full Linux binary for a helper that
// runs as the session user when the instance cannot write /usr/bin. Never
// run this user-writable copy as root.
func StageUserBinary(ctx context.Context, b backend.Backend, workspace string) error {
	return stageUserBinary(ctx, b, workspace, binstore.Default().FullBinary)
}

func stageUserBinary(ctx context.Context, b backend.Backend, workspace string, resolve func(context.Context, string) (*binstore.Artifact, error)) error {
	// The user's home is resolved only inside the instance. Keep remote
	// output, including any login banner or error text, out of diagnostics.
	var platform bytes.Buffer
	probe := b.ExecCommandQuiet(workspace, []string{"sh", "-c", "uname -s && uname -m"})
	probe.Stdout = &platform
	if err := runUserStage(ctx, probe); err != nil {
		return err
	}
	arch, err := linuxArch(platform.Bytes())
	if err != nil {
		return errors.New("need Linux amd64 or arm64")
	}
	artifact, err := resolve(ctx, arch)
	if err != nil {
		return errors.New("no matching Linux helper")
	}
	bin, err := artifact.Open()
	if err != nil {
		return errors.New("cannot read the Linux helper")
	}
	defer bin.Close()
	if err := ctx.Err(); err != nil {
		return err
	}

	// Keep CopyFile's transport-specific stdin handling. /tmp can be
	// mounted noexec, so test the candidate only in its final directory.
	stage := stageBinaryPath()
	installed := false
	defer func() {
		if !installed {
			_ = runUserStage(context.Background(), b.ExecCommandQuiet(workspace, []string{
				"sh", "-c", `rm -f "$1"; case "$HOME" in /*) rm -f "$HOME/.fleet/bin/${1##*/}" ;; esac`, "sh", stage,
			}))
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = bin.Close() })
	err = b.CopyFile(workspace, bin, stage, 0o600)
	stop()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errors.New("cannot copy the Linux helper")
	}
	cmd := b.ExecCommandQuiet(workspace, []string{"sh", "-c", installUserBinary, "sh", stage, artifact.SHA256, version.Version})
	if err := runUserStage(ctx, cmd); err != nil {
		return err
	}
	installed = true
	return nil
}

const installUserBinary = `set -e
case "$HOME" in /*) ;; *) exit 1 ;; esac
umask 077
mkdir -p "$HOME/.fleet/bin"
cd "$HOME/.fleet/bin"
candidate=${1##*/}
trap 'rm -f "$candidate"' EXIT
mv -f "$1" "$candidate"
printf '%s  %s\n' "$2" "$candidate" | sha256sum -c - >/dev/null
chmod 0700 "$candidate"
actual=$("./$candidate" version)
[ "$actual" = "$3" ]
[ ! -d fleet ]
mv -f "$candidate" fleet`

func runUserStage(ctx context.Context, cmd *backend.Cmd) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return errors.New("cannot run the helper installer")
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	defer stop()
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot install the helper in the user's home")
	}
	return nil
}
