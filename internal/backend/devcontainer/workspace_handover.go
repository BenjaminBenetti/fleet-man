package devcontainer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/redact"
)

// workspace_handover.go is what `up` does differently when the daemon runs as
// root on Linux.
//
// A root daemon clones every checkout as root:root. The devcontainer CLI
// normally closes the gap between the host's user and the container's by
// rebuilding the image with the remoteUser's uid changed to the host's
// (updateRemoteUserUID), but it cannot move a user onto uid 0, which the
// image's root already holds. The remoteUser keeps its own uid, cannot write
// the workspace bind-mounted into its container, and the repo's first
// lifecycle command that writes there (an `npm ci`) fails with EACCES.
//
// The user's uid is only known once the image is built and the container
// exists, and the lifecycle commands run inside the same `devcontainer up`.
// So a root daemon splits the up in two and hands the checkout over between
// the halves:
//
//	devcontainer up --skip-post-create   container running, no lifecycle command yet
//	docker exec -u <remoteUser> id       the remoteUser's uid and gid
//	chown -R uid:gid <checkout>          on the host, by the daemon (chownTree)
//	devcontainer run-user-commands       onCreate … postAttach, as the remoteUser
//
// The checkout ends up owned as it would be under a daemon run by an ordinary
// user: by whoever works in it. It assumes docker does not remap user
// namespaces (its default), so that a container's uid is the same uid on the
// host.

// ===========================================
// Root daemon detection
// ===========================================

// daemonIsRoot reports whether this process owns the checkouts it makes as
// root, which is when up hands them over. Linux only: the devcontainer CLI
// rewrites uids only there too, and Docker Desktop's file sharing presents a
// bind mount as the container's own user whoever holds it on the host. A
// package var so tests can run either path whatever user runs them.
var daemonIsRoot = func() bool {
	return runtime.GOOS == "linux" && os.Geteuid() == 0
}

// ===========================================
// Ownership handover
// ===========================================

// chownWorkspace is chownTree, a package var so tests can record the handover
// without the privilege a real chown to another user takes.
var chownWorkspace = chownTree

// handOverWorkspace gives the checkout at workspaceDir to the user the
// container's lifecycle commands and sessions run as: result's remoteUser, or
// the image's own user when the CLI named none. A container that runs as root
// already owns root's checkout, and nothing is changed. Each handover is noted
// in jobLog, so a provisioning log shows who the workspace went to.
func handOverWorkspace(workspaceDir string, result *backend.UpResult, jobLog io.Writer) error {
	uid, gid, err := containerUserIDs(result.ContainerID, result.RemoteUser)
	if err != nil {
		return err
	}
	if uid == 0 {
		return nil
	}
	fmt.Fprintf(jobLog, "fleet: handing the workspace to the container's user %s (%d:%d)\n", userLabel(result.RemoteUser), uid, gid)
	if err := chownWorkspace(workspaceDir, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %d:%d: %w", workspaceDir, uid, gid, err)
	}
	flog.Info("devcontainer workspace handed over", "workspace", workspaceDir, "container", result.ContainerID, "user", result.RemoteUser, "uid", uid, "gid", gid)
	return nil
}

// containerUserIDs asks the container for user's uid and primary gid, as
// numbers, since the host has no account by that name to look them up under.
// An empty user asks as the image's own user, which is who the devcontainer
// CLI falls back to as well.
func containerUserIDs(containerID, user string) (uid, gid int, err error) {
	args := []string{"exec"}
	if user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, containerID, "sh", "-c", "id -u && id -g")
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("looking up the ids of the container's user %s: %w", userLabel(user), err)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("looking up the ids of the container's user %s: unexpected answer %q", userLabel(user), strings.TrimSpace(string(out)))
	}
	if uid, err = strconv.Atoi(fields[0]); err == nil {
		gid, err = strconv.Atoi(fields[1])
	}
	if err != nil || uid < 0 || gid < 0 {
		return 0, 0, fmt.Errorf("looking up the ids of the container's user %s: unexpected answer %q", userLabel(user), strings.TrimSpace(string(out)))
	}
	return uid, gid, nil
}

// userLabel names a container user for a log line or an error: the user, or
// what an empty one stands for.
func userLabel(user string) string {
	if user == "" {
		return "(the image's default)"
	}
	return user
}

// ===========================================
// Lifecycle commands
// ===========================================

// runLifecycleCommands runs the lifecycle commands (onCreate, updateContent,
// postCreate, postStart, postAttach) that an `up --skip-post-create` held
// back, through `devcontainer run-user-commands` on the exact container up
// made. env is up's own environment, so ${localEnv:…} in the config resolves
// as it would have inside up, and the commands get the same SSH_AUTH_SOCK.
//
// Its log (stderr) goes where up's does: os.Stderr and jobLog. A failure
// carries that log, redacted like up's, under the same "devcontainer up
// failed" heading a failing lifecycle command always had.
func runLifecycleCommands(workspaceDir, containerID string, env []string, jobLog io.Writer) error {
	args := []string{"run-user-commands", "--workspace-folder", workspaceDir, "--container-id", containerID}
	remoteEnv, err := sshLifecycleArgs()
	if err != nil {
		return err
	}
	cmd := exec.Command("devcontainer", append(args, remoteEnv...)...)
	cmd.Env = env

	var stdoutBuf bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &stdoutBuf)
	var stderrBuf strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderrBuf, jobLog)

	runErr := cmd.Run()
	if runErr == nil {
		runErr = lifecycleOutcomeError(stdoutBuf.Bytes())
	}
	if runErr == nil {
		return nil
	}
	if detail := redact.EnvText(strings.TrimSpace(stderrBuf.String())); detail != "" {
		return fmt.Errorf("devcontainer up failed in the lifecycle commands: %w\n%s", runErr, detail)
	}
	return fmt.Errorf("devcontainer up failed in the lifecycle commands: %w", runErr)
}

// lifecycleOutcomeError reads the result `devcontainer run-user-commands`
// printed on stdout and returns an error when it names an outcome other than
// success. The CLI exits non-zero for those as well; this keeps a version that
// did not from passing a failed lifecycle command off as a provisioned
// instance. Output that is not a result at all is not treated as a failure.
func lifecycleOutcomeError(stdout []byte) error {
	var result struct {
		Outcome     string `json:"outcome"`
		Message     string `json:"message"`
		Description string `json:"description"`
	}
	if json.Unmarshal(bytes.TrimSpace(stdout), &result) != nil || result.Outcome == "" || result.Outcome == "success" {
		return nil
	}
	detail := strings.TrimSpace(result.Message + " " + result.Description)
	if detail == "" {
		return fmt.Errorf("outcome %q", result.Outcome)
	}
	return fmt.Errorf("outcome %q: %s", result.Outcome, detail)
}
