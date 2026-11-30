package tui

import (
	"os/exec"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
)

// shared.go exports the parts of the TUI's client-side logic the desktop GUI's
// bridge (internal/gui/bridge) runs too, so both clients mint the same session
// names, run the same in-instance scripts and drive the same host browser. It
// holds no logic of its own.

// BrowserProxyPort is the port the browser proxy listens on inside an instance.
const BrowserProxyPort = browserProxyPort

// BrowserDataDir is the profile directory of an instance's host browser.
func BrowserDataDir(fleetName, instanceName string, multiplePerFleet bool) string {
	return browserDataDir(fleetName, instanceName, multiplePerFleet)
}

// BrowserRunning reports whether a browser owns dataDir.
func BrowserRunning(dataDir string) bool {
	_, running := existingBrowserPID(dataDir)
	return running
}

// LaunchBrowser opens a Chromium-based browser on initialURL through the proxy
// on localPort.
func LaunchBrowser(localPort int, dataDir, initialURL string) error {
	return launchBrowser(localPort, dataDir, initialURL)
}

// StopBrowser ends the browser that owns dataDir.
func StopBrowser(dataDir string) error { return killExistingBrowser(dataDir) }

// PresetSessionScript creates a layout preset's sessions and starts each
// pane's command.
func PresetSessionScript(sessions, commands []string) string {
	return buildPresetSessionScript(sessions, commands)
}

// ShipSessionScript creates the session that ships the PR at url with tool.
func ShipSessionScript(session, url, tool string) string {
	return buildShipSessionScript(session, url, tool)
}

// LoginSessionScript creates the session an agent tool's login runs in.
func LoginSessionScript(session string, tool fleet.LoginTool) string {
	return loginSessionScript(session, tool)
}

// NewSessionScript creates one detached session.
func NewSessionScript(session string) string { return newSessionScript(session) }

// SessionInGroup reports whether a session belongs to a group of an instance.
func SessionInGroup(sanitizedInstance, sessionName, groupID string) bool {
	return sessionInGroup(sanitizedInstance, sessionName, groupID)
}

// FreshShellCommand is the in-instance command of a shell outside tmux.
func FreshShellCommand(config *configutil.Config) []string { return freshShellCommand(config) }

// LastLine is the last non-blank line of a script's output: the reason it
// failed.
func LastLine(s string) string { return lastNonEmptyLine(s) }

// KubeLoginHereCommand is connection c's login plugin, run on this machine.
func KubeLoginHereCommand(c *fleetgrpc.KubeCluster) (*exec.Cmd, error) {
	return kubeLoginHereCommand(c)
}

// DaemonLogCommand streams the local daemon's log from a minimum level ("all",
// "error", "warn" or "info").
func DaemonLogCommand(level string) *exec.Cmd {
	for _, l := range daemonLogLevels {
		if strings.EqualFold(l.label, level) {
			return daemonLogStreamCommand(l)
		}
	}
	return daemonLogStreamCommand(daemonLogLevels[0])
}

// UpdateScript downloads and installs the latest fleet.
const UpdateScript = updateScript

// CopyTouchesHost reports whether a delegated copy reads or writes this
// machine, the case the user confirms.
func CopyTouchesHost(src, dst string) bool { return copyTouchesHost(src, dst) }

// CopyHostEffects words what a delegated copy does to this machine.
func CopyHostEffects(fleetName, instance, src, dst string, open bool) []string {
	return copyConfirmHostEffects(copyRequest{fleet: fleetName, instance: instance, src: src, dst: dst, open: open})
}

// ResolveDelegatedEndpoint resolves an endpoint typed inside an instance.
func ResolveDelegatedEndpoint(arg, fleetName, instance string) fleetclient.ResolvedEndpoint {
	return resolveTUIEndpoint(arg, fleetName, instance)
}

// DelegatedCopyPolicy resolves a delegated copy's paths on this machine.
func DelegatedCopyPolicy() fleetclient.CopyLocalPolicy { return tuiLocalPolicy{} }

// OpenDelivered opens a delivered file with its default application.
func OpenDelivered(dst fleetclient.ResolvedEndpoint, dest string) (string, error) {
	return openDelivered(dst, dest)
}

// DelegatedCopyLine words a finished delegated copy.
func DelegatedCopyLine(src, dst, dest string, opened bool, err, openErr error) string {
	return fileCopyDoneMsg{src: src, dst: dst, dest: dest, opened: opened, err: err, openErr: openErr}.statusLine()
}

// CopyDestinationLabel words a delegated copy's destination.
func CopyDestinationLabel(dst string) string { return copyDstLabel(dst) }

// PingErrorText words a failed ping of a registered remote.
func PingErrorText(url string, err error) string { return armadaPingErrText(url, err) }

// RepoFromRemote is the owner/repo of a git remote.
func RepoFromRemote(remote string) string { return repoFromRemote(remote) }

// OpenInTerminal opens a new terminal window running command.
func OpenInTerminal(command []string) error { return openInTerminal(command) }

// LocalMCPConfig is the mcp.json snippet for the daemon's loopback MCP server.
func LocalMCPConfig() string { return localMcpConfigJSON() }

// RemoteMCPConfig is the mcp.json snippet for reaching the daemon's MCP server
// at its public URL.
func RemoteMCPConfig(publicURL string) string { return remoteMcpConfigJSON(publicURL) }
