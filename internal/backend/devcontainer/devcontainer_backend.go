package devcontainer

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/agentsock"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/devmeta"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
	"github.com/BenjaminBenetti/fleet-man/internal/redact"
)

// DevcontainerBackend implements backend.Backend using the devcontainer
// and docker CLIs.
type DevcontainerBackend struct {
	verbose bool

	// workspaceDir is the workspace folder of the instance the backend was
	// bound to (BindWorkspace); DownByKey removes what was made for it.
	workspaceDir string

	userCache   map[string]string
	userMissAt  map[string]time.Time // last failed user resolution, to throttle re-resolves
	userCacheMu sync.Mutex
}

// userResolveRetryInterval throttles re-resolving a container whose user
// couldn't be determined, so a persistently-unresolvable container can't make
// the per-second poll re-spawn the resolution subprocesses every tick.
const userResolveRetryInterval = 15 * time.Second

// New creates a new DevcontainerBackend.
func New(opts ...Option) *DevcontainerBackend {
	devcontainerBackend := &DevcontainerBackend{
		userCache:  make(map[string]string),
		userMissAt: make(map[string]time.Time),
	}
	for _, opt := range opts {
		opt(devcontainerBackend)
	}
	return devcontainerBackend
}

// containerUser returns the user fleet's direct `docker exec -u` paths
// (ListSessions, CaptureAllSessions, RunScript, AgentToolProbe) must act as so
// they operate on the SAME tmux server as the `devcontainer exec` paths
// (create/attach). That user is the devcontainer remoteUser — see
// resolveContainerUser. The answer is cached to avoid re-resolving on every
// poll. Only a non-empty answer is cached permanently: an empty result (a
// just-started or gone container, or a transient probe failure) must be
// re-resolved later so it self-heals, but re-resolution is throttled to
// userResolveRetryInterval so a stuck container can't re-spawn the resolution
// subprocesses every tick. Caching "" permanently would, now that the backend
// is reused across poll ticks, pin every later exec to the wrong user forever.
func (devcontainerBackend *DevcontainerBackend) containerUser(containerID string) string {
	devcontainerBackend.userCacheMu.Lock()
	if cached, ok := devcontainerBackend.userCache[containerID]; ok {
		devcontainerBackend.userCacheMu.Unlock()
		return cached
	}
	if missAt, ok := devcontainerBackend.userMissAt[containerID]; ok && time.Since(missAt) < userResolveRetryInterval {
		devcontainerBackend.userCacheMu.Unlock()
		return ""
	}
	devcontainerBackend.userCacheMu.Unlock()

	user := devcontainerBackend.resolveContainerUser(containerID)

	devcontainerBackend.userCacheMu.Lock()
	if user != "" {
		// Cache a real answer permanently; clear any prior miss.
		devcontainerBackend.userCache[containerID] = user
		delete(devcontainerBackend.userMissAt, containerID)
	} else {
		// Record the miss so the next ticks back off instead of re-resolving.
		devcontainerBackend.userMissAt[containerID] = time.Now()
	}
	devcontainerBackend.userCacheMu.Unlock()
	return user
}

// resolveContainerUser determines who `devcontainer exec` operates as — the
// devcontainer remoteUser — so the direct `docker exec -u` paths run as the
// same user and share its tmux server. Resolving the authoritative user (rather
// than guessing it from socket ownership) is what keeps create and list from
// landing on different per-uid tmux sockets. Tries, cheapest-and-surest first:
//
//  1. remoteUser from the container's `devcontainer.metadata` label — the value
//     the CLI itself stamped at `up` time. Pure `docker inspect`, no Node, so it
//     is safe on the per-second poll path (and runs only on a cache miss).
//  2. `devcontainer exec ... id -un` — ground truth, asked of the CLI directly,
//     for the rare container whose metadata carries no remoteUser. One Node
//     call, cached by the caller, never on the steady-state path. The env probe
//     is disabled so the username is the only thing on stdout.
//  3. the legacy ownership heuristic — last resort only.
//
// The authoritative answers are sanity-checked: a metadata remoteUser that isn't
// a usable runtime username (e.g. an unsubstituted "${localEnv:USER}") is
// rejected so it can't be cached and route every `docker exec -u` to a user that
// doesn't exist — re-creating the very bug this resolves.
func (devcontainerBackend *DevcontainerBackend) resolveContainerUser(containerID string) string {
	if user := remoteUserFromMetadata(containerID); devmeta.LooksLikeUsername(user) {
		return user
	}
	if user := devcontainerBackend.remoteUserViaExec(containerID); devmeta.LooksLikeUsername(user) {
		return user
	}
	return containerUserHeuristic(containerID)
}

// remoteUserViaExec asks the devcontainer CLI who it execs as. --default-user-env-probe
// none skips the login-shell env capture (faster, and keeps a noisy ~/.bashrc
// off stdout so the username is all that comes back).
func (devcontainerBackend *DevcontainerBackend) remoteUserViaExec(containerID string) string {
	workspaceDir := workspaceFolderForContainer(containerID)
	if workspaceDir == "" {
		return ""
	}
	out, err := exec.Command("devcontainer",
		"exec", "--default-user-env-probe", "none", "--workspace-folder", workspaceDir,
		"id", "-un").Output()
	if err != nil {
		return ""
	}
	// Take the last line: with --default-user-env-probe none the username is the
	// only stdout, but this is belt-and-suspenders against a stray banner line.
	// resolveContainerUser validates the token via devmeta.LooksLikeUsername.
	out = bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(out, '\n'); i >= 0 {
		out = bytes.TrimSpace(out[i+1:])
	}
	return string(out)
}

// containerUserHeuristic is the legacy last-resort guess: the owner of an active
// non-root tmux socket dir, else the first /home/<user>. It is fragile — a
// non-fleet user that happens to hold a tmux socket (e.g. an image's `app` user
// running its own tmux) poisons it, which is exactly why the authoritative
// remoteUser lookups in resolveContainerUser run first. tmux creates
// /tmp/tmux-$UID/ per user; the [1-9]* glob skips /tmp/tmux-0/ (root).
func containerUserHeuristic(containerID string) string {
	out, err := exec.Command("docker", "exec", containerID, "sh", "-c",
		`for d in /tmp/tmux-[1-9]*/; do [ -d "$d" ] && stat -c %U "$d" 2>/dev/null && exit; done; `+
			`for d in /home/*/; do [ -d "$d" ] && stat -c %U "$d" 2>/dev/null && exit; done`).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Up provisions a devcontainer for the given workspace folder.
func (devcontainerBackend *DevcontainerBackend) Up(workspaceDir string, mounts []backend.Mount) (*backend.UpResult, error) {
	return devcontainerBackend.up(backend.UpRequest{WorkspaceDir: workspaceDir, Mounts: mounts}, nil, io.Discard)
}

// UpContext is Up for a provisioning job: the same `devcontainer up`, with the
// CLI's log teed into the job's provisioning log (backend.JobLogFrom) as it
// runs. The run is NOT tied to ctx's cancellation: killing the CLI mid
// `docker run` could leave a container that nothing records, so a cancelled
// job stops once up returns instead (create's stopIfCancelled tears down what
// it made).
func (devcontainerBackend *DevcontainerBackend) UpContext(ctx context.Context, req backend.UpRequest) (*backend.UpResult, error) {
	return devcontainerBackend.up(req, nil, backend.JobLogFrom(ctx))
}

// Rebuild recreates the workspace's container in place by re-running
// `devcontainer up --remove-existing-container`: the existing container is
// removed and a fresh one is provisioned from the (possibly edited)
// devcontainer.json / Dockerfile. The host-side workspace bind mount is
// preserved, so uncommitted work in the checkout survives; the new container
// gets a new ID, returned in UpResult. containerID is unused — the devcontainer
// CLI matches the container by workspace-folder label (and up's
// pruneStaleContainers already drops it), so --remove-existing-container is the
// belt-and-braces signal of rebuild intent. A future "full" rebuild could add
// --build-no-cache to force a from-scratch image build.
func (devcontainerBackend *DevcontainerBackend) Rebuild(_, workspaceDir string, mounts []backend.Mount) (*backend.UpResult, error) {
	return devcontainerBackend.up(backend.UpRequest{WorkspaceDir: workspaceDir, Mounts: mounts}, []string{"--remove-existing-container"}, io.Discard)
}

// RebuildContext is Rebuild for a provisioning job, teeing the CLI's log into
// the job's provisioning log the way UpContext does (and, like it, not
// interrupted by ctx's cancellation).
func (devcontainerBackend *DevcontainerBackend) RebuildContext(ctx context.Context, _ string, req backend.UpRequest) (*backend.UpResult, error) {
	return devcontainerBackend.up(req, []string{"--remove-existing-container"}, backend.JobLogFrom(ctx))
}

// SupportsRebuild reports true: the devcontainer backend can recreate a
// container in place from its workspace folder.
func (devcontainerBackend *DevcontainerBackend) SupportsRebuild() bool {
	return true
}

// up runs `devcontainer up` for the given workspace folder. Any mounts
// in the slice are translated into `--mount type=bind,source=L,target=C`
// flags so they appear inside the container alongside the SSH agent
// socket and the workspace itself. memoryLimitGB, when above 0, caps the
// container's memory (see applyMemoryLimit). extraArgs are passed through verbatim to
// the `up` subcommand (Rebuild uses it for --remove-existing-container).
// jobLog receives the CLI's log (its stderr) as it runs: the provisioning log
// of the job that asked, or io.Discard. Whatever reads it redacts it; the
// failure detail this returns is redacted here (redact.EnvText), since the
// CLI's docker run line carries every containerEnv value as -e KEY=VALUE.
//
// When the workspace's devcontainer.json declares its own mount at the
// same container path as one of the fleet-supplied mounts, the user's
// entry is temporarily stripped from the file before launching the
// devcontainer CLI and restored once up returns. Without this, docker
// rejects the resulting `docker run` invocation with "Duplicate mount
// point" and the instance enters StatusFailed. Fleet's mount wins by
// design — the user's per-fleet agent state should override whatever
// the repo's devcontainer.json was pointing at.
//
// A daemon running as root holds the lifecycle commands back
// (--skip-post-create), gives the checkout to the container's user, and only
// then runs them: see workspace_handover.go for why and how.
func (devcontainerBackend *DevcontainerBackend) up(req backend.UpRequest, extraArgs []string, jobLog io.Writer) (*backend.UpResult, error) {
	workspaceDir, mounts, memoryLimitGB := req.WorkspaceDir, req.Mounts, req.MemoryLimitGB
	// Refuse unsupported mounts before anything is pruned or rewritten.
	mountArgs, err := customMountArgs(mounts)
	if err != nil {
		return nil, err
	}

	restore, err := neutralizeConflictingMounts(workspaceDir, mounts)
	if err != nil {
		return nil, err
	}
	defer restore()
	restoreMemory, memoryApplied, err := applyMemoryLimit(workspaceDir, memoryLimitGB)
	if err != nil {
		return nil, err
	}
	defer restoreMemory()

	// Isolate the devcontainer CLI's scratch directory for this invocation.
	// The CLI materialises its generated `updateUID.Dockerfile-<ver>` under a
	// FIXED name in `$TMPDIR/devcontainercli-runner/`, writing a temp sibling
	// and renaming it onto that path. Two concurrent `devcontainer up`
	// processes that share one TMPDIR therefore collide on the rename and one
	// dies with `ENOENT ... rename .../updateUID.Dockerfile-<ver>`. A
	// per-invocation TMPDIR gives each process its own runner dir, so
	// concurrent ups never race (guarded by integration test
	// 600_concurrent_up_distinct, the #63 regression).
	runnerTmp, err := os.MkdirTemp("", "fleet-devcontainer-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(runnerTmp)

	gpuArgs, gpuNote, err := acceleratorOverride(workspaceDir, runnerTmp, req.Accelerator)
	if err != nil {
		return nil, err
	}
	if gpuNote != "" {
		fmt.Fprintln(jobLog, gpuNote)
	}

	// A root daemon's checkout is root's, which the container's user cannot
	// write: its lifecycle commands wait until the checkout is handed over.
	handover := daemonIsRoot()

	args := append([]string{"up", "--workspace-folder", workspaceDir}, gpuArgs...)
	if handover {
		args = append(args, "--skip-post-create")
	}
	args = append(args, extraArgs...)
	args, err = devcontainerUpArgs(args)
	if err != nil {
		return nil, err
	}
	sshArgs, err := sshUpArgs()
	if err != nil {
		return nil, err
	}
	args = append(args, sshArgs...)
	args = append(args, mountArgs...)
	cmd := exec.Command("devcontainer", args...)
	// ${localEnv:SSH_AUTH_SOCK} in the config (a project's own agent mount)
	// must resolve to the user's real agent, not the daemon's relay socket.
	environ := os.Environ()
	if configMentionsAgent(workspaceDir) {
		environ = agentsock.WithOriginAgent(environ)
	}
	env, err := devcontainerEnv(environ)
	if err != nil {
		return nil, err
	}
	cmd.Env = withIsolatedTmp(env, runnerTmp)

	// Capture stdout for JSON parsing, tee to os.Stdout so it appears
	// in log files when run from the TUI background process.
	var stdoutBuf bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &stdoutBuf)

	// Always tee stderr (the CLI's log: build output, lifecycle commands) to
	// os.Stderr and the job's provisioning log. A buffer captures it for
	// inclusion in error messages.
	var stderrBuf strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderrBuf, jobLog)

	// Drop any docker container still labelled with this workspace
	// folder before provisioning. The devcontainer CLI matches existing
	// containers by `devcontainer.local_folder=<wsDir>` and silently
	// reuses one when found — if a previous instance under the same
	// name left a container behind (failed Down, mid-creation crash,
	// hand-edited state), reuse binds the new instance to a container
	// whose workspace mount no longer maps anywhere, and subsequent
	// `devcontainer exec` calls fail with runc's "current working
	// directory is outside of container mount namespace root" check.
	devcontainerBackend.pruneStaleContainers(workspaceDir)

	if err := cmd.Run(); err != nil {
		detail := redact.EnvText(strings.TrimSpace(stderrBuf.String()))
		if detail != "" {
			return nil, fmt.Errorf("devcontainer up failed: %w\n%s", err, detail)
		}
		return nil, fmt.Errorf("devcontainer up failed: %w", err)
	}

	var result backend.UpResult
	if err := json.Unmarshal(stdoutBuf.Bytes(), &result); err != nil {
		return nil, fmt.Errorf("failed to parse devcontainer up output: %w\nraw: %s", err, stdoutBuf.String())
	}

	if result.Outcome != "success" {
		return nil, fmt.Errorf("devcontainer up returned outcome %q", result.Outcome)
	}

	if len(gpuArgs) == 0 && gpuNote != "" && gpuNote != projectGPUNote {
		result.Warnings = append(result.Warnings, gpuNote)
	}

	// A cap that could not go in the config goes on the running container:
	// late, but better than an instance that can take the whole host. Failing
	// that is a warning, not a failed create, since the instance itself works.
	if !memoryApplied {
		if err := capContainerMemory(result.ContainerID, memoryLimitGB); err != nil {
			warning := "memory limit not applied: " + err.Error()
			fmt.Fprintln(jobLog, warning)
			result.Warnings = append(result.Warnings, warning)
		}
	}

	if handover {
		// A failed handover is a warning: the lifecycle commands still run, and
		// one that cannot write the workspace says so right under this line.
		if err := handOverWorkspace(workspaceDir, &result, jobLog); err != nil {
			warning := "workspace not handed to the container's user: " + err.Error()
			fmt.Fprintln(jobLog, warning)
			result.Warnings = append(result.Warnings, warning)
		}
		if err := runLifecycleCommands(workspaceDir, result.ContainerID, cmd.Env, jobLog); err != nil {
			return nil, err
		}
	}

	return &result, nil
}

// devcontainerUpArgs appends the optional --update-remote-user-uid-default
// flag based on the FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID env var.
func devcontainerUpArgs(base []string) ([]string, error) {
	mode := strings.TrimSpace(os.Getenv("FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID"))
	switch mode {
	case "", "default":
		return base, nil
	case "never", "on", "off":
		return append(base, "--update-remote-user-uid-default", mode), nil
	default:
		return nil, fmt.Errorf("invalid FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID value %q (valid: default, never, on, off)", mode)
	}
}

// withIsolatedTmp returns env with TMPDIR pointed at dir, replacing any
// inherited TMPDIR. The devcontainer CLI (Node's os.tmpdir()) reads TMPDIR
// first on Unix, so this redirects its `devcontainercli-runner` scratch into a
// per-invocation directory — see Up for why that race-proofing matters.
func withIsolatedTmp(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if strings.HasPrefix(e, "TMPDIR=") {
			continue
		}
		out = append(out, e)
	}
	return append(out, "TMPDIR="+dir)
}

// devcontainerEnv applies BuildKit-related env tweaks based on the
// FLEET_DEVCONTAINER_BUILDKIT env var.
func devcontainerEnv(base []string) ([]string, error) {
	mode := strings.TrimSpace(os.Getenv("FLEET_DEVCONTAINER_BUILDKIT"))
	switch mode {
	case "", "auto":
		return base, nil
	case "never":
		return append(base, "DOCKER_BUILDKIT=0"), nil
	default:
		return nil, fmt.Errorf("invalid FLEET_DEVCONTAINER_BUILDKIT value %q (valid: auto, never)", mode)
	}
}

// Exec runs `devcontainer exec` in the given workspace folder, logging a
// single timed "container exec" event when it completes.
func (devcontainerBackend *DevcontainerBackend) Exec(workspaceDir string, command []string) error {
	cmd := devcontainerBackend.rawExec(workspaceDir, command)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	start := time.Now()
	err := cmd.Run()
	flog.ContainerExec("devcontainer", workspaceDir, command, time.Since(start), err)
	return err
}

// ExecCommand returns an unstarted *backend.Cmd for running a command inside
// a workspace via `devcontainer exec`. Because *Cmd shadows the run methods,
// it logs a single timed "container exec" event when the caller runs it via
// Run/Output/CombinedOutput. Hot polling loops should use ExecCommandQuiet.
func (devcontainerBackend *DevcontainerBackend) ExecCommand(workspaceDir string, command []string) *backend.Cmd {
	return backend.NewCmd(devcontainerBackend.rawExec(workspaceDir, command), func(d time.Duration, err error) {
		flog.ContainerExec("devcontainer", workspaceDir, command, d, err)
	})
}

// ExecCommandQuiet is ExecCommand without any event-log entries.
func (devcontainerBackend *DevcontainerBackend) ExecCommandQuiet(workspaceDir string, command []string) *backend.Cmd {
	return backend.NewCmd(devcontainerBackend.rawExec(workspaceDir, command), nil)
}

// rawExec builds the underlying `devcontainer exec` *exec.Cmd shared by
// ExecCommand and ExecCommandQuiet.
func (devcontainerBackend *DevcontainerBackend) rawExec(workspaceDir string, command []string) *exec.Cmd {
	args := execArgs(workspaceDir, command)
	return exec.Command("devcontainer", args...)
}

// CopyFile streams src into the container over stdin. `devcontainer exec` runs
// `docker exec` without a PTY over a clean binary channel that delivers stdin
// EOF, so the StreamWriteScript `cat > tmp` reliably terminates here.
func (devcontainerBackend *DevcontainerBackend) CopyFile(workspaceDir string, src io.Reader, remotePath string, mode int) error {
	cmd := devcontainerBackend.ExecCommand(workspaceDir, backend.StreamWriteScript(remotePath, mode))
	return copyFile(cmd, src, remotePath)
}

func copyFile(cmd *backend.Cmd, src io.Reader, remotePath string) error {
	cmd.Stdin = src
	if out, err := cmd.CombinedOutputWithTimeout(backend.CopyTimeout); err != nil {
		return fmt.Errorf("copy into %q: %w (%s)", remotePath, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// pruneStaleContainers force-removes any docker container labelled
// `devcontainer.local_folder=<workspaceDir>`. Called from Up() so that
// reusing an instance name (same wsDir on disk) never silently rebinds
// to a leftover container with a broken workspace mount. Errors are
// logged but non-fatal: if cleanup genuinely fails, the subsequent
// `devcontainer up` will surface a real error.
func (devcontainerBackend *DevcontainerBackend) pruneStaleContainers(workspaceDir string) {
	if workspaceDir == "" {
		return
	}
	listCmd := exec.Command("docker", "ps", "-a", "-q",
		"--filter", "label=devcontainer.local_folder="+workspaceDir)
	out, err := listCmd.Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to list stale containers for %s: %v\n", workspaceDir, err)
		return
	}
	for _, id := range strings.Fields(string(out)) {
		rmCmd := exec.Command("docker", "rm", "-f", id)
		if rmOut, err := rmCmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to remove stale container %s: %v\n%s\n",
				id, err, strings.TrimSpace(string(rmOut)))
		}
	}
}

// Down stops and removes a container by ID using docker directly.
// If the container was produced by Clone (carries the fleet.clone.image
// label), the committed image is removed afterwards so cloned-instance
// teardown does not leak intermediate images. Image-rm failures are
// logged but non-fatal — the container is already gone, which is what
// callers actually need.
func (devcontainerBackend *DevcontainerBackend) Down(containerID string) error {
	cloneImage := cloneImageForContainer(containerID)
	// Capture the container's volumes before removing it — `docker inspect`
	// no longer reports them once the container is gone.
	volumes := volumesForContainer(containerID)

	cmd := exec.Command("docker", "rm", "-f", containerID)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}

	// Remove the volumes the container mounted. `docker rm` leaves named
	// volumes behind, so an instance whose devcontainer declared a
	// `type=volume` mount (or pulled in a feature like docker-in-docker)
	// would otherwise leak a volume on every teardown. Docker refuses to
	// delete a volume still referenced by another container, so anything
	// shared with a sibling instance survives — only this instance's own
	// volumes go. Best-effort: a failure leaks a volume but the container
	// (what callers need gone) is already removed.
	for _, vol := range volumes {
		rmCmd := exec.Command("docker", "volume", "rm", vol)
		if rmOut, err := rmCmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to remove volume %s: %v\n%s\n",
				vol, err, strings.TrimSpace(string(rmOut)))
		}
	}

	if cloneImage != "" {
		rmiCmd := exec.Command("docker", "rmi", cloneImage)
		if rmiOut, err := rmiCmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to remove clone image %s: %v\n%s\n",
				cloneImage, err, strings.TrimSpace(string(rmiOut)))
		}
	}
	return nil
}

// Stop stops a container by ID without removing it.
func (devcontainerBackend *DevcontainerBackend) Stop(containerID string) error {
	cmd := exec.Command("docker", "stop", containerID)
	cmd.Stdout = io.Discard
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Start starts an existing container by ID and then fires the devcontainer
// postStartCommand lifecycle hook so a resumed instance behaves like one
// brought up by any other devcontainer tool (issue #179). A bare `docker
// start` leaves postStartCommand un-run because docker knows nothing about
// devcontainer lifecycle, so we follow it with `devcontainer
// run-user-commands` (see runPostStart). The post-start step is best-effort:
// the container is already running, so a hook failure is logged rather than
// reverting the instance to stopped and desyncing fleet's state from docker.
func (devcontainerBackend *DevcontainerBackend) Start(containerID string) error {
	cmd := exec.Command("docker", "start", containerID)
	cmd.Stdout = io.Discard
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	devcontainerBackend.runPostStart(containerID)
	return nil
}

// runPostStart re-runs the devcontainer postStartCommand (and postAttachCommand)
// for a just-started container via `devcontainer run-user-commands`. That
// subcommand re-runs only the lifecycle commands whose markers are stale
// relative to the container's start time — postStart and postAttach — while
// leaving the create-time commands (onCreate/updateContent/postCreate)
// untouched, because their markers are pinned to the unchanged container
// creation time. It never recreates the container, so the instance keeps its
// identity (unlike `up`, which could rebuild on config drift).
//
// The workspace folder is recovered from the container's
// `devcontainer.local_folder` label — the same label the CLI stamps at `up`
// time — so Start needs only the container ID. Best-effort: a missing label or
// a non-zero exit is logged (output already teed to fleet.log) and swallowed,
// since the container is running regardless.
func (devcontainerBackend *DevcontainerBackend) runPostStart(containerID string) {
	workspaceDir := workspaceFolderForContainer(containerID)
	if workspaceDir == "" {
		flog.Warn("devcontainer post-start skipped: container has no workspace-folder label", "container", containerID)
		return
	}

	cmd := exec.Command("devcontainer", runUserCommandsArgs(workspaceDir, containerID)...)
	// Tee output to the process stdio so the postStart script's output (and
	// any failure detail) reaches the log file under the TUI's background
	// process, exactly like up().
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	start := time.Now()
	if err := cmd.Run(); err != nil {
		flog.Warn("devcontainer post-start failed", "container", containerID, "workspace", workspaceDir, "ms", flog.MillisSince(start), "err", err)
		return
	}
	flog.Info("devcontainer post-start ran", "container", containerID, "workspace", workspaceDir, "ms", flog.MillisSince(start))
}

// runUserCommandsArgs builds the `devcontainer run-user-commands` argument list
// for the exact container just started, avoiding a second label-based lookup
// that could select another container. Threads the SSH agent socket through with
// --remote-env so a postStart hook that talks to git/ssh sees the same agent
// the workspace was created with — mirroring devcontainer exec.
func runUserCommandsArgs(workspaceDir, containerID string) []string {
	args := []string{"run-user-commands", "--workspace-folder", workspaceDir, "--container-id", containerID}
	args = append(args, sshExecArgs(workspaceDir)...)
	return args
}

// workspaceFolderForContainer returns the host workspace folder a container was
// provisioned from, read from the `devcontainer.local_folder` label the CLI
// stamps at `up` time (and that Clone re-applies to cloned containers). Returns
// "" when the inspect fails or the label is absent.
func workspaceFolderForContainer(containerID string) string {
	inspected, err := inspectContainer(containerID)
	if err != nil || inspected.Config.Labels == nil {
		return ""
	}
	return inspected.Config.Labels[devcontainerLocalFolderLabel]
}

// Stats returns CPU and memory usage for the given container IDs.
func (devcontainerBackend *DevcontainerBackend) Stats(containerIDs []string) (map[string]*backend.ContainerStats, error) {
	if len(containerIDs) == 0 {
		return nil, nil
	}

	args := append([]string{"stats", "--no-stream", "--format", "{{.ID}}\t{{.CPUPerc}}\t{{.MemUsage}}"}, containerIDs...)
	cmd := exec.Command("docker", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	result := make(map[string]*backend.ContainerStats)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) < 3 {
			continue
		}

		id := fields[0]
		cpuStr := strings.TrimSuffix(strings.TrimSpace(fields[1]), "%")
		cpuPct, _ := backend.ParseFloat(cpuStr)
		cpuMillicores := cpuPct * 10

		memParts := strings.SplitN(fields[2], "/", 2)
		memMB := parseMemToMB(strings.TrimSpace(memParts[0]))

		for _, requestedID := range containerIDs {
			if strings.HasPrefix(requestedID, id) || strings.HasPrefix(id, requestedID) {
				result[requestedID] = &backend.ContainerStats{
					CPUMillicores: cpuMillicores,
					MemoryMB:      memMB,
				}
			}
		}
	}

	return result, nil
}

// Logs streams docker logs for a container.
func (devcontainerBackend *DevcontainerBackend) Logs(containerID string, follow bool) error {
	args := []string{"logs"}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, containerID)

	cmd := exec.Command("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// LogsCommand returns an unstarted *exec.Cmd for streaming container logs.
func (devcontainerBackend *DevcontainerBackend) LogsCommand(containerID string, follow bool) *exec.Cmd {
	args := []string{"logs"}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, containerID)
	return exec.Command("docker", args...)
}

// CaptureAllSessions lists and captures every tmux session inside a
// container in one docker exec call.
func (devcontainerBackend *DevcontainerBackend) CaptureAllSessions(containerID, script string) backend.AllSessions {
	args := []string{"exec"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, containerID, "sh", "-c", script)
	cmd := exec.Command("docker", args...)
	out, err := cmd.Output()
	if err != nil {
		return backend.AllSessions{OK: false}
	}
	sessions, files, hookMissing := backend.ParseCaptureOutput(string(out))
	return backend.AllSessions{
		Sessions:          sessions,
		ExtraFiles:        files,
		HookScriptMissing: hookMissing,
		OK:                true,
	}
}

// ListSessions lists tmux sessions inside the container with a direct
// `docker exec`, bypassing the devcontainer CLI's Node cold start (the session
// poller runs every second, where that cold start dominated CPU). It runs as
// the container's non-root user — the owner of fleet's tmux sessions — reusing
// the cached user lookup, exactly as CaptureAllSessions does. Returns "" on
// exec failure (e.g. no tmux server), which the caller reads as "no sessions".
func (devcontainerBackend *DevcontainerBackend) ListSessions(containerID string) string {
	args := []string{"exec"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, containerID, "sh", "-c", backend.ListSessionsScript)
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// RunScript runs an arbitrary script directly inside the container as the
// container's non-root session user via `docker exec` — the same direct path
// CaptureAllSessions/ListSessions use, bypassing the devcontainer Node CLI. A
// tmux session created here lands under that user's socket, exactly where the
// session poller (also -u that user) reads, so it surfaces in the TUI.
func (devcontainerBackend *DevcontainerBackend) RunScript(containerID, script string) (string, error) {
	args := []string{"exec"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, containerID, "sh", "-c", script)
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

// AgentToolProbe detects which agent tool is running inside a container.
func (devcontainerBackend *DevcontainerBackend) AgentToolProbe(containerID string) (string, bool) {
	args := []string{"exec"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, containerID, "sh", "-c", backend.ToolProbeScript)
	cmd := exec.Command("docker", args...)
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return backend.ParseToolProbeOutput(string(out))
}

// SupportsSharedMounts reports that the devcontainer backend honors
// caller-supplied mounts, binding each one's host LocalPath via
// `devcontainer up --mount` flags.
func (devcontainerBackend *DevcontainerBackend) SupportsSharedMounts() bool {
	return true
}

// customMountArgs translates a slice of backend.Mount values into the
// `--mount type=bind,...` flag pairs accepted by `devcontainer up`.
// Returns nil for an empty input so callers can append unconditionally.
// Every scope binds its LocalPath: docker shares the daemon host's
// filesystem.
//
// A ReadOnly mount is refused: `devcontainer up --mount` only accepts
// type, source, target and external, so it cannot be made read-only, and
// mounting it writable would silently drop the request. Clone's `docker
// run` refuses it too, so an instance gets the same mounts however it was
// made.
func customMountArgs(mounts []backend.Mount) ([]string, error) {
	if len(mounts) == 0 {
		return nil, nil
	}
	args := make([]string, 0, len(mounts)*2)
	for _, mount := range mounts {
		if mount.LocalPath == "" || mount.ContainerPath == "" {
			continue
		}
		if mount.ReadOnly {
			return nil, fmt.Errorf("mount %s: the devcontainer backend cannot mount read-only", mount.ContainerPath)
		}
		args = append(args, "--mount", "type=bind,source="+mount.LocalPath+",target="+mount.ContainerPath)
	}
	return args, nil
}

// EditorURI returns a VS Code devcontainer remote URI.
func (devcontainerBackend *DevcontainerBackend) EditorURI(workspaceDir string, projectName string) (string, bool) {
	hexPath := hex.EncodeToString([]byte(workspaceDir))
	uri := fmt.Sprintf("vscode-remote://dev-container+%s/workspaces/%s", hexPath, projectName)
	return uri, true
}

// PortForwardCommand returns an unstarted *exec.Cmd that forwards localPort
// on the host to remotePort inside the container using socat via docker exec.
func (devcontainerBackend *DevcontainerBackend) PortForwardCommand(containerID string, localPort, remotePort int) *exec.Cmd {
	script := fmt.Sprintf(
		`socat TCP-LISTEN:%d,fork,reuseaddr EXEC:"docker exec -i %s socat STDIO TCP\\:localhost\\:%d"`,
		localPort, containerID, remotePort,
	)
	return exec.Command("sh", "-c", script)
}

// ForwardStdioCommand bridges one connection from inside the container.
// The Application panel's private relays listen only on loopback. Even on
// Linux that requires an in-container bridge. Minimal images may lack
// socat, but the panel has already staged fleet as the session user.
func (devcontainerBackend *DevcontainerBackend) ForwardStdioCommand(containerID string, remotePort int) (*exec.Cmd, bool) {
	args := []string{"exec", "-i"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	const bridge = `if command -v socat >/dev/null 2>&1; then exec socat STDIO "TCP:localhost:$1"; fi
if [ -x /usr/bin/fleet ] && ! [ "$HOME/.fleet/bin/fleet" -nt /usr/bin/fleet ]; then exec /usr/bin/fleet appview stdio "$1"; fi
exec "$HOME/.fleet/bin/fleet" appview stdio "$1"`
	args = append(args, containerID, "sh", "-c", bridge, "sh", strconv.Itoa(remotePort))
	return exec.Command("docker", args...), true
}

// SupportsMicSink reports that devcontainer instances can host the virtual
// microphone: `docker exec -i` is a local, low-latency stdin stream.
func (devcontainerBackend *DevcontainerBackend) SupportsMicSink() bool {
	return true
}

// MicSinkCommand returns an unstarted *exec.Cmd running the virtual-microphone
// sink inside the container over a plain `docker exec -i`: no TTY (the stream is
// binary PCM) and no devcontainer CLI (a Node cold start per attach, and its
// exec does not stream stdin promptly). It runs as the devcontainer remoteUser —
// the user whose tmux sessions, and therefore whose recorders, the private sound
// server must belong to. The staged binary is addressed by absolute path so the
// sink does not depend on the exec user's PATH.
func (devcontainerBackend *DevcontainerBackend) MicSinkCommand(containerID string) (*exec.Cmd, bool) {
	args := []string{"exec", "-i"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(append(args, containerID), fleetlaunch.MicSinkArgv()...)
	return exec.Command("docker", args...), true
}

func (devcontainerBackend *DevcontainerBackend) OutputSourceCommand(containerID string) (*exec.Cmd, bool) {
	args := []string{"exec", "-i"}
	if user := devcontainerBackend.containerUser(containerID); user != "" {
		args = append(args, "-u", user)
	}
	args = append(append(args, containerID), fleetlaunch.OutputSourceArgv()...)
	return exec.Command("docker", args...), true
}

// Status reports the live state of a docker container by reading
// `docker inspect --format {{.State.Status}}` (see inspectLiveStatus).
func (devcontainerBackend *DevcontainerBackend) Status(containerID string) backend.LiveStatus {
	if containerID == "" {
		return backend.LiveStatusUnknown
	}
	cmd := exec.Command("docker", "inspect", "--format", "{{.State.Status}}", containerID)
	out, err := cmd.Output()
	var stderr []byte
	if exitErr, ok := err.(*exec.ExitError); ok {
		stderr = exitErr.Stderr
	}
	return inspectLiveStatus(string(out), string(stderr), err)
}

// inspectLiveStatus maps a `docker inspect --format {{.State.Status}}` run
// into the coarser backend.LiveStatus enum: running/restarting → running;
// exited/paused/dead/created → stopped; removing, or no such container →
// missing; everything else (and probe errors) → unknown so callers preserve
// whatever was persisted. A gone container fails the inspect with "No such
// object" (docker inspect names no object type) or "No such container",
// capitalized or not depending on the docker version.
func inspectLiveStatus(stdout, stderr string, err error) backend.LiveStatus {
	if err != nil {
		lower := strings.ToLower(stderr)
		if strings.Contains(lower, "no such container") || strings.Contains(lower, "no such object") {
			return backend.LiveStatusMissing
		}
		return backend.LiveStatusUnknown
	}
	switch strings.TrimSpace(stdout) {
	case "running", "restarting":
		return backend.LiveStatusRunning
	case "exited", "paused", "dead", "created":
		return backend.LiveStatusStopped
	case "removing":
		return backend.LiveStatusMissing
	default:
		return backend.LiveStatusUnknown
	}
}

// ResolveHostname returns the container's IP address obtained via
// `docker inspect`. For local Docker containers this is directly reachable.
func (devcontainerBackend *DevcontainerBackend) ResolveHostname(containerID string) (string, bool) {
	out, err := exec.Command("docker", "inspect",
		"--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",
		containerID,
	).Output()
	if err != nil {
		return "", false
	}
	ip := strings.TrimSpace(string(out))
	if ip == "" {
		return "", false
	}
	return ip, true
}
