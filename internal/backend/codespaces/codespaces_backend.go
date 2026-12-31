package codespaces

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
)

// ===========================================
// Backend
// ===========================================

// CodespacesBackend implements backend.Backend using the GitHub CLI (gh).
// The "containerID" for codespaces is the codespace name returned by
// `gh codespace create`.
type CodespacesBackend struct {
	verbose          bool
	repo             string // GitHub repo (owner/repo)
	machine          string // machine type (e.g. "basicLinux32gb")
	idleTimeout      string // idle timeout (e.g. "30m")
	devcontainerPath string // path to devcontainer.json in repo
	branch           string // git branch (empty = repo default)

	// nameCache maps workspaceDir to the real codespace name assigned by
	// GitHub. Populated by Up() so that subsequent ExecCommand calls on
	// the same backend instance use the correct name.
	nameCache map[string]string

	// sshConfigs caches SSH connection info keyed by codespace name.
	// Populated by Up() (generation) or RegisterName() (loading from disk).
	// When present, methods use native `ssh` instead of `gh codespace ssh`
	// for proper PTY allocation.
	sshConfigs map[string]sshConfig

	// cacheMu guards nameCache and sshConfigs: the server's pollers share one
	// backend per instance across goroutines.
	cacheMu sync.RWMutex
}

// New creates a new CodespacesBackend.
func New(opts ...Option) *CodespacesBackend {
	codespacesBackend := &CodespacesBackend{
		nameCache:  make(map[string]string),
		sshConfigs: make(map[string]sshConfig),
	}
	for _, opt := range opts {
		opt(codespacesBackend)
	}
	return codespacesBackend
}

// RegisterName associates a workspace dir with its real codespace name.
// This allows ExecCommand and other methods to use the correct name
// when called from contexts that know the container ID (e.g. the TUI).
// Also loads any existing SSH config from disk so that native SSH is
// used for subsequent commands.
func (codespacesBackend *CodespacesBackend) RegisterName(workspaceDir, codespace string) {
	codespacesBackend.cacheName(workspaceDir, codespace)
	codespacesBackend.loadSSHConfig(codespace, workspaceDir)
}

// resolveCodespaceName returns the real codespace name for a workspace dir.
// Checks the cache first (populated by Up or RegisterName), then falls
// back to deriving from the path.
func (codespacesBackend *CodespacesBackend) resolveCodespaceName(workspaceDir string) string {
	codespacesBackend.cacheMu.RLock()
	name, ok := codespacesBackend.nameCache[workspaceDir]
	codespacesBackend.cacheMu.RUnlock()
	if ok {
		return name
	}
	return codespaceName(workspaceDir)
}

// cacheName records the codespace name for a workspace dir.
func (codespacesBackend *CodespacesBackend) cacheName(workspaceDir, codespace string) {
	codespacesBackend.cacheMu.Lock()
	codespacesBackend.nameCache[workspaceDir] = codespace
	codespacesBackend.cacheMu.Unlock()
}

// cacheSSHConfig records a codespace's SSH connection info.
func (codespacesBackend *CodespacesBackend) cacheSSHConfig(csName string, config sshConfig) {
	codespacesBackend.cacheMu.Lock()
	codespacesBackend.sshConfigs[csName] = config
	codespacesBackend.cacheMu.Unlock()
}

// cachedSSHConfig returns a codespace's SSH connection info, if cached.
func (codespacesBackend *CodespacesBackend) cachedSSHConfig(csName string) (sshConfig, bool) {
	codespacesBackend.cacheMu.RLock()
	defer codespacesBackend.cacheMu.RUnlock()
	config, ok := codespacesBackend.sshConfigs[csName]
	return config, ok
}

// ===========================================
// Lifecycle
// ===========================================

// Up creates a GitHub Codespace. workspaceDir is used to derive the display
// name. The repo is set via WithRepo at construction time. The mounts
// argument is ignored — Codespaces are managed by GitHub and the gh CLI
// cannot inject host bind mounts.
func (codespacesBackend *CodespacesBackend) Up(workspaceDir string, _ []backend.Mount) (*backend.UpResult, error) {
	displayName := codespaceName(workspaceDir)

	args := []string{"codespace", "create", "--repo", codespacesBackend.repo, "--display-name", displayName}
	if codespacesBackend.branch != "" {
		args = append(args, "--branch", codespacesBackend.branch)
	}
	if codespacesBackend.machine != "" {
		args = append(args, "--machine", codespacesBackend.machine)
	}
	if codespacesBackend.idleTimeout != "" {
		args = append(args, "--idle-timeout", codespacesBackend.idleTimeout)
	}
	if codespacesBackend.devcontainerPath != "" {
		args = append(args, "--devcontainer-path", codespacesBackend.devcontainerPath)
	}

	cmd := exec.Command("gh", args...)
	// Always tee stderr to os.Stderr so output reaches the log file
	// when run from the TUI background process.
	var stderrBuf strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderrBuf)

	out, err := cmd.Output()
	if err != nil {
		stderr := stderrBuf.String()
		if isAuthScopeError(stderr) {
			return nil, fmt.Errorf("%s%s", ErrPrefixAuthScope, "gh auth token is missing the \"codespace\" scope")
		}
		if isMachineSelectionError(stderr) {
			return nil, fmt.Errorf("%s%s", ErrPrefixMachine, "machine type required — configure one in Settings > Codespaces")
		}
		if isCodespaceLimitError(stderr) {
			return nil, fmt.Errorf("%s%s", ErrPrefixLimit, "codespace limit reached")
		}
		return nil, fmt.Errorf("gh codespace create failed: %w\nstderr: %s", err, strings.TrimSpace(stderr))
	}

	csName := strings.TrimSpace(string(out))
	if csName == "" {
		return nil, fmt.Errorf("gh codespace create returned empty name")
	}

	// Cache the real name so ExecCommand can find it later.
	codespacesBackend.cacheName(workspaceDir, csName)

	// Wait for the codespace to become available.
	if err := codespacesBackend.waitForState(csName, "Available", 5*time.Minute); err != nil {
		return nil, err
	}

	// Generate SSH config for native SSH access with proper PTY support.
	// Non-fatal: methods fall back to gh codespace ssh if this fails.
	_, _ = codespacesBackend.generateSSHConfig(csName, workspaceDir)

	return &backend.UpResult{
		Outcome:               "success",
		ContainerID:           csName,
		RemoteUser:            "codespace",
		RemoteWorkspaceFolder: "/workspaces",
	}, nil
}

// Down deletes a codespace permanently.
func (codespacesBackend *CodespacesBackend) Down(containerID string) error {
	codespacesBackend.cacheMu.Lock()
	delete(codespacesBackend.sshConfigs, containerID)
	codespacesBackend.cacheMu.Unlock()
	cmd := exec.Command("gh", "codespace", "delete", "-c", containerID, "--force")
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Stop stops a running codespace.
func (codespacesBackend *CodespacesBackend) Stop(containerID string) error {
	cmd := exec.Command("gh", "codespace", "stop", "-c", containerID)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Start resumes a stopped codespace using the GitHub REST API.
func (codespacesBackend *CodespacesBackend) Start(containerID string) error {
	cmd := exec.Command("gh", "api", "-X", "POST",
		fmt.Sprintf("/user/codespaces/%s/start", containerID))
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh api start codespace: %w", err)
	}

	return codespacesBackend.waitForState(containerID, "Available", 5*time.Minute)
}

// ===========================================
// Execution
// ===========================================

// Exec runs an interactive command inside a codespace via SSH, logging a
// single timed "container exec" event when it completes.
func (codespacesBackend *CodespacesBackend) Exec(workspaceDir string, command []string) error {
	cmd := codespacesBackend.rawExec(workspaceDir, command)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	start := time.Now()
	err := cmd.Run()
	flog.ContainerExec("codespaces", workspaceDir, command, time.Since(start), err)
	return err
}

// ExecCommand returns an unstarted *backend.Cmd for running a command inside
// a codespace via SSH. Because *Cmd shadows the run methods, it logs a single
// timed "container exec" event when the caller runs it via
// Run/Output/CombinedOutput. Hot polling loops should use ExecCommandQuiet.
func (codespacesBackend *CodespacesBackend) ExecCommand(workspaceDir string, command []string) *backend.Cmd {
	return backend.NewCmd(codespacesBackend.rawExec(workspaceDir, command), func(d time.Duration, err error) {
		flog.ContainerExec("codespaces", workspaceDir, command, d, err)
	})
}

// ExecCommandQuiet is ExecCommand without any event-log entries.
func (codespacesBackend *CodespacesBackend) ExecCommandQuiet(workspaceDir string, command []string) *backend.Cmd {
	return backend.NewCmd(codespacesBackend.rawExec(workspaceDir, command), nil)
}

// PipeExecCommand explicitly disables PTY allocation for binary streams,
// including when a user's generated SSH config requests a terminal.
func (codespacesBackend *CodespacesBackend) PipeExecCommand(workspaceDir string, command []string) *backend.Cmd {
	name := codespacesBackend.resolveCodespaceName(workspaceDir)
	return backend.NewCmd(codespacesBackend.sshCommand(name, command, false), nil)
}

// rawExec builds the underlying `gh codespace ssh` *exec.Cmd shared by
// ExecCommand and ExecCommandQuiet.
func (codespacesBackend *CodespacesBackend) rawExec(workspaceDir string, command []string) *exec.Cmd {
	name := codespacesBackend.resolveCodespaceName(workspaceDir)
	return codespacesBackend.sshCommand(name, command, true)
}

// CopyFile streams src into the codespace over stdin. It deliberately builds a
// NON-PTY ssh command (allocPTY=false): the PTY that ExecCommand allocates for
// interactive work runs a line discipline that mangles raw binary (a 0x04 byte
// reads as EOF, truncating the file). Without a PTY the channel is a clean
// 8-bit pipe, and OpenSSH/gh half-close stdin on EOF, so the StreamWriteScript
// `cat > tmp` terminates and the bytes survive intact.
func (codespacesBackend *CodespacesBackend) CopyFile(workspaceDir string, src io.Reader, remotePath string, mode int) error {
	name := codespacesBackend.resolveCodespaceName(workspaceDir)
	cmd := backend.NewCmd(codespacesBackend.sshCommand(name, backend.StreamWriteScript(remotePath, mode), false), nil)
	cmd.Stdin = src
	if out, err := cmd.CombinedOutputWithTimeout(backend.CopyTimeout); err != nil {
		return fmt.Errorf("copy into %q: %w (%s)", remotePath, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ===========================================
// Monitoring
// ===========================================

// Stats returns CPU and memory usage for the given codespace names.
// Uses SSH to read process stats from each codespace concurrently.
func (codespacesBackend *CodespacesBackend) Stats(containerIDs []string) (map[string]*backend.ContainerStats, error) {
	return backend.ConcurrentStats(containerIDs, codespacesBackend.fetchStats)
}

// Logs streams codespace creation logs.
func (codespacesBackend *CodespacesBackend) Logs(containerID string, follow bool) error {
	args := []string{"codespace", "logs", "-c", containerID}
	if follow {
		args = append(args, "--follow")
	}

	cmd := exec.Command("gh", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// LogsCommand returns an unstarted *exec.Cmd for streaming codespace logs.
func (codespacesBackend *CodespacesBackend) LogsCommand(containerID string, follow bool) *exec.Cmd {
	args := []string{"codespace", "logs", "-c", containerID}
	if follow {
		args = append(args, "--follow")
	}
	return exec.Command("gh", args...)
}

// CaptureAllSessions lists and captures every tmux session inside a
// codespace in a single SSH round trip.
func (codespacesBackend *CodespacesBackend) CaptureAllSessions(containerID, script string) backend.AllSessions {
	cmd := codespacesBackend.sshCommand(containerID, []string{script}, false)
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

// ListSessions lists tmux sessions inside a codespace over a single SSH round
// trip (same path as CaptureAllSessions). Returns "" on failure.
func (codespacesBackend *CodespacesBackend) ListSessions(containerID string) string {
	out, err := codespacesBackend.sshCommand(containerID, []string{backend.ListSessionsScript}, false).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// RunScript runs an arbitrary script directly inside the codespace over a single
// SSH round trip (same path as CaptureAllSessions). Returns the combined output
// and a non-nil error when the exec itself fails.
func (codespacesBackend *CodespacesBackend) RunScript(containerID, script string) (string, error) {
	out, err := codespacesBackend.sshCommand(containerID, []string{script}, false).CombinedOutput()
	return string(out), err
}

// AgentToolProbe detects which agent tool is running inside a codespace.
func (codespacesBackend *CodespacesBackend) AgentToolProbe(containerID string) (string, bool) {
	cmd := codespacesBackend.sshCommand(containerID, []string{backend.ToolProbeScript}, false)
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return backend.ParseToolProbeOutput(string(out))
}

// ===========================================
// Integration
// ===========================================

// EditorURI returns a VS Code URI for connecting to a GitHub Codespace.
func (codespacesBackend *CodespacesBackend) EditorURI(workspaceDir string, projectName string) (string, bool) {
	name := codespacesBackend.resolveCodespaceName(workspaceDir)
	uri := fmt.Sprintf("vscode://github.codespaces/connect?name=%s", name)
	return uri, true
}

// PortForwardCommand returns an unstarted *exec.Cmd that forwards localPort
// on the host to remotePort inside the codespace using `gh codespace ports forward`.
//
// gh expects the mapping as "<remote-port>:<local-port>", which is the
// opposite order from `coder port-forward --tcp=<local>:<remote>`.
func (codespacesBackend *CodespacesBackend) PortForwardCommand(containerID string, localPort, remotePort int) *exec.Cmd {
	mapping := fmt.Sprintf("%d:%d", remotePort, localPort)
	return exec.Command("gh", "codespace", "ports", "forward", mapping, "-c", containerID)
}

// SupportsMicSink reports that codespaces have no virtual microphone yet. This
// is "not built", not "cannot work": `gh codespace ssh` streams stdin fine (it
// is what CopyFile uses). What is unproven is the rest — live audio over a WAN
// ssh hop, and running the staged binary as the codespace's session user — and
// a microphone that stutters is worse than none. Enable it here once validated.
func (codespacesBackend *CodespacesBackend) SupportsMicSink() bool {
	return false
}

// MicSinkCommand: see SupportsMicSink.
func (codespacesBackend *CodespacesBackend) MicSinkCommand(string) (*exec.Cmd, bool) {
	return nil, false
}

// ForwardStdioCommand returns (nil, false): the gh CLI has no
// single-connection stdio bridge, so callers fall back to
// PortForwardCommand bound to a host-local port.
func (codespacesBackend *CodespacesBackend) ForwardStdioCommand(containerID string, remotePort int) (*exec.Cmd, bool) {
	return nil, false
}

// ResolveHostname returns ("", false) for GitHub Codespaces because they
// are remote and not directly reachable by IP from the host.
func (codespacesBackend *CodespacesBackend) ResolveHostname(containerID string) (string, bool) {
	return "", false
}

// SupportsSharedMounts reports false: GitHub Codespaces are provisioned
// by GitHub's control plane and the gh CLI does not expose a way to
// inject host bind mounts.
func (codespacesBackend *CodespacesBackend) SupportsSharedMounts() bool {
	return false
}

// SupportsClone reports false: GitHub Codespaces have no clone
// primitive — they are managed by GitHub and ephemeral by design.
func (codespacesBackend *CodespacesBackend) SupportsClone() bool {
	return false
}

// Clone is unsupported for GitHub Codespaces.
func (codespacesBackend *CodespacesBackend) Clone(sourceContainerID, destWorkspaceDir string, mounts []backend.Mount) (*backend.UpResult, error) {
	return nil, fmt.Errorf("codespaces backend does not support cloning")
}

// SupportsRebuild reports true: `gh codespace rebuild` recreates the dev
// container inside an existing codespace.
func (codespacesBackend *CodespacesBackend) SupportsRebuild() bool {
	return true
}

// Rebuild recreates the dev container inside the codespace via
// `gh codespace rebuild`. The codespace VM and its name are unchanged and the
// user's code is preserved by GitHub — only the container is rebuilt — so the
// returned UpResult carries the same containerID. mounts are ignored (the gh
// CLI cannot inject host bind mounts). After triggering the rebuild we wait for
// the codespace to report Available again and regenerate the SSH config (the
// fresh container may present new connection details), mirroring Up. A future
// "full" rebuild could pass --full to also drop cached Docker images.
func (codespacesBackend *CodespacesBackend) Rebuild(containerID, workspaceDir string, _ []backend.Mount) (*backend.UpResult, error) {
	if containerID == "" {
		return nil, fmt.Errorf("codespaces rebuild requires a codespace name")
	}

	cmd := exec.Command("gh", "codespace", "rebuild", "-c", containerID)
	var stderrBuf strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderrBuf)
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gh codespace rebuild failed: %w\nstderr: %s", err, strings.TrimSpace(stderrBuf.String()))
	}

	// Wait for the rebuild to settle back to Available before reporting success,
	// then refresh cached connection info. generateSSHConfig is best-effort
	// (methods fall back to `gh codespace ssh` if it fails), as in Up.
	if err := codespacesBackend.waitForState(containerID, "Available", 5*time.Minute); err != nil {
		return nil, err
	}
	codespacesBackend.cacheName(workspaceDir, containerID)
	_, _ = codespacesBackend.generateSSHConfig(containerID, workspaceDir)

	return &backend.UpResult{
		Outcome:               "success",
		ContainerID:           containerID,
		RemoteUser:            "codespace",
		RemoteWorkspaceFolder: "/workspaces",
	}, nil
}

// Status reports the live state of a GitHub Codespace via
// `gh codespace view`. GitHub's lifecycle: Available → running;
// Shutdown/Archived → stopped (the most common drift the live probe
// catches: a codespace stopped overnight by the idle timeout while
// fleet still showed it as running). Transitional states like
// Starting/Provisioning/Queued map to unknown so the persisted
// state isn't clobbered while the transition completes.
func (codespacesBackend *CodespacesBackend) Status(containerID string) backend.LiveStatus {
	if containerID == "" {
		return backend.LiveStatusUnknown
	}
	info, err := codespacesBackend.getCodespace(containerID)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr := string(exitErr.Stderr)
			if strings.Contains(stderr, "not found") || strings.Contains(stderr, "could not find codespace") {
				return backend.LiveStatusMissing
			}
		}
		return backend.LiveStatusUnknown
	}
	switch info.State {
	case "Available":
		return backend.LiveStatusRunning
	case "Shutdown", "Archived":
		return backend.LiveStatusStopped
	default:
		return backend.LiveStatusUnknown
	}
}

// ===========================================
// Internal helpers
// ===========================================

// getCodespace fetches codespace details via `gh codespace view`.
// The returned error is wrapped with %w so that callers can use
// errors.As to recover the underlying *exec.ExitError (and its
// captured stderr) when they need to distinguish "missing" from
// other failure modes.
func (codespacesBackend *CodespacesBackend) getCodespace(name string) (*codespaceInfo, error) {
	cmd := exec.Command("gh", "codespace", "view", "-c", name, "--json", "name,displayName,state")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh codespace view: %w", err)
	}

	var info codespaceInfo
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("parsing codespace view output: %w", err)
	}

	return &info, nil
}

// waitForState polls until the codespace reaches the desired state or times out.
func (codespacesBackend *CodespacesBackend) waitForState(name, desiredState string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		info, err := codespacesBackend.getCodespace(name)
		if err == nil && info.State == desiredState {
			return nil
		}
		time.Sleep(3 * time.Second)
	}

	return fmt.Errorf("codespace %q did not reach state %q within %v", name, desiredState, timeout)
}

// fetchStats reads CPU and memory stats from a codespace via SSH.
func (codespacesBackend *CodespacesBackend) fetchStats(csName string) (*backend.ContainerStats, error) {
	cmd := codespacesBackend.sshCommand(csName, []string{"ps", "-eo", "pcpu=,rss=", "--no-headers"}, false)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	return backend.AggregatePSStats(out), nil
}
