package state

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/control"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/flog"
)

// The base-path definitions live in internal/fleetpaths (the dependency-free
// leaf both the client and server may import); the wrappers below delegate so
// server code keeps its historical state.* names without a second copy of any
// path rule. In particular WarnPath is a cross-boundary contract — the server
// WRITES the file (WriteWarn) and the TUI READS it via fleetpaths.WarnPath —
// so the two sides must derive it from the same definition or the post-create
// warning banner silently stops surfacing.

// FleetDir returns the base directory for fleet state.
func FleetDir() string {
	return fleetpaths.Dir()
}

// StatePath returns the path to the state file.
func StatePath() string {
	return filepath.Join(FleetDir(), "state.json")
}

// WorkspacesDir returns the base directory for instance workspace clones.
func WorkspacesDir() string {
	return fleetpaths.WorkspacesDir()
}

// WarnPath returns the path to the host-side warning file for a single
// instance. The TUI watches this path after StatusRunning and surfaces
// the first line as a banner — a non-existent file simply means
// "no warnings". Producers should use WriteWarn rather than constructing
// the path manually so all warnings end up in the same well-known place.
func WarnPath(fleetName, instanceName string) string {
	return fleetpaths.WarnPath(fleetName, instanceName)
}

// InstanceCreationLogPath returns the path of an instance's creation log, the
// file a provisioning job writes its output to (see
// fleetpaths.InstanceCreationLogPath; the TUI reads the same path).
func InstanceCreationLogPath(fleetName, instanceName string) string {
	return fleetpaths.InstanceCreationLogPath(fleetName, instanceName)
}

// TriggerLogsDir returns the host directory that holds an automation trigger's
// recorded event logs: ~/.fleet/logs/<fleet>/trigger/<trigger>/. The daemon
// writes one event-<timestamp>.log per firing here (keeping the most recent
// 100); the TriggerLogs RPC reads them back. Fleet and trigger names are reduced
// to safe single path segments so a crafted name cannot escape the logs tree —
// the writer and the reader both go through here, so they always agree on the
// same directory.
func TriggerLogsDir(fleetName, triggerName string) string {
	return filepath.Join(FleetDir(), "logs", safeLogSegment(fleetName), "trigger", safeLogSegment(triggerName))
}

// AutomationWatchPath returns the file the automation scheduler persists its
// watch list to (~/.fleet/automation/watch.json): the runs it has spawned and
// still has to launch or reap, so a daemon restart picks them back up.
func AutomationWatchPath() string {
	return filepath.Join(FleetDir(), "automation", "watch.json")
}

// SyncLocationDir returns the host folder that keeps a fleet's own copy of
// one location's agent login files (~/.fleet/sync/<fleet>/loc/<location>/,
// location a cluster connection's id): each tool's credential file at its
// path below the fleet's mount root (syncpolicy.Table.Credentials), written
// by that location's sync and removed by a logout there. The automation
// login check reads it, so a firing needs no cluster call. Both names are
// reduced to safe single path segments, like TriggerLogsDir's.
func SyncLocationDir(fleetName, location string) string {
	return filepath.Join(SyncFleetDir(fleetName), "loc", safeLogSegment(location))
}

// SyncFleetDir returns the host folder of a fleet's shared-state sync
// (~/.fleet/sync/<fleet>/): the sync hub's state (hub/, blobs/, conflicts/),
// the daemon host's and each login store's manifests, and the login stores
// (loc/, SyncLocationDir). Kept when the fleet is destroyed, like its shared
// folders under WorkspacesDir, so a fleet made again under its name picks up
// where it left off.
func SyncFleetDir(fleetName string) string {
	return filepath.Join(FleetDir(), "sync", safeLogSegment(fleetName))
}

// safeLogSegment reduces name to one filesystem-safe path segment: it keeps
// letters, digits, and -._, maps everything else to '_', and collapses the
// empty / "." / ".." forms (which would escape or alias a directory) to "_".
func safeLogSegment(name string) string {
	out := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, name)
	if out == "" || out == "." || out == ".." {
		return "_"
	}
	return out
}

// BuildkitDir returns the per-fleet host directory that holds the shared
// buildkit server's unix socket and build cache. It lives next to (not inside)
// the per-instance workspace clones — like the agentic mount dirs — so it
// survives instance churn and is shared by every instance in the fleet. The
// buildkit container bind-mounts this directory and creates buildkitd.sock
// inside it; instances bind-mount it read-write to reach that socket.
func BuildkitDir(fleetName string) string {
	return filepath.Join(WorkspacesDir(), fleetName, ".buildkit")
}

// DebCacheDir returns the per-fleet host directory that holds the shared deb
// package cache (the apt-cacher-ng container's on-disk cache). Like BuildkitDir
// it lives next to the per-instance workspace clones so it survives instance
// churn, is shared by every instance in the fleet, and persists across fleet
// teardown (warming the next fleet of the same name).
func DebCacheDir(fleetName string) string {
	return filepath.Join(WorkspacesDir(), fleetName, ".aptcache")
}

// ImageCacheDir returns the per-fleet host directory that holds the shared
// docker image cache (the registry pull-through container's on-disk storage).
// Same lifecycle/sharing rationale as BuildkitDir and DebCacheDir.
func ImageCacheDir(fleetName string) string {
	return filepath.Join(WorkspacesDir(), fleetName, ".imgcache")
}

// ControlDir returns the host directory bind-mounted into an instance to
// carry the control socket. It is per-instance (not per-fleet) so the host
// can tell which instance a received message came from, and it lives under
// the instance's workspace tree so it shares that tree's lifecycle (created
// when the instance is and cleaned up with it).
func ControlDir(fleetName, instanceName string) string {
	return filepath.Join(WorkspacesDir(), fleetName, instanceName, control.HostDirName)
}

// ControlSocketPath returns the host path of an instance's control socket.
// The basename comes from control.SocketName so the host listener and the
// in-container client agree on the same file through the bind mount.
func ControlSocketPath(fleetName, instanceName string) string {
	return filepath.Join(ControlDir(fleetName, instanceName), control.SocketName)
}

// writeWarnFile writes the banner file only (no event-log record). Errors are
// intentionally swallowed: warning files are best-effort surfacing of
// non-fatal failures during instance creation, and a write failure here
// must not itself fail the creation flow. Callers can assume the
// function returns immediately and never panics.
//
// The logs directory is created first: it may not exist yet on a fresh
// ~/.fleet, and without it the write would silently fail — which previously
// made best-effort warnings (e.g. a cache-setup failure) invisible to the user.
func writeWarnFile(fleetName, instanceName, warning string) {
	p := WarnPath(fleetName, instanceName)
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	_ = os.WriteFile(p, []byte(warning), 0644)
}

// WriteWarn writes the warning banner AND records it to the event log so
// user-visible non-fatal failures appear in ~/.fleet/fleet.log.
func WriteWarn(fleetName, instanceName, warning string) {
	writeWarnFile(fleetName, instanceName, warning)
	flog.Warn("instance warning", "fleet", fleetName, "instance", instanceName, "warn", warning)
}

// PrependWarn puts warning in FRONT of the instance's existing banner (if any)
// instead of replacing it. The TUI surfaces the banner's first line once the
// instance is running, so this is for a warning that must not be shadowed by
// the best-effort provisioning steps that WriteWarn around it — while keeping
// their text in the file. Recorded to the event log like WriteWarn.
func PrependWarn(fleetName, instanceName, warning string) {
	banner := warning
	if existing, err := os.ReadFile(WarnPath(fleetName, instanceName)); err == nil && len(existing) > 0 {
		banner = warning + "\n" + string(existing)
	}
	writeWarnFile(fleetName, instanceName, banner)
	// Only the NEW warning goes to fleet.log; the existing banner text was
	// logged when it was written.
	flog.Warn("instance warning", "fleet", fleetName, "instance", instanceName, "warn", warning)
}

// WriteWarnQuiet writes the banner WITHOUT an event-log record. Poll loops
// use this so a persistently-failing per-tick warning cannot flood fleet.log.
func WriteWarnQuiet(fleetName, instanceName, warning string) {
	writeWarnFile(fleetName, instanceName, warning)
}

// ReplaceWarnLine keeps one line of the instance's banner up to date: every
// line starting with prefix goes, and line (when not empty) goes in front,
// the rest kept in their order. It reports whether the banner changed; a new
// or changed line is recorded to the event log like WriteWarn, a line taken
// off is not. For a warning a periodic check puts on and takes off again
// (one whose text moves, say a count down to a deadline).
func ReplaceWarnLine(fleetName, instanceName, prefix, line string) bool {
	existing, _ := os.ReadFile(WarnPath(fleetName, instanceName))
	var kept []string
	old := ""
	for _, l := range strings.Split(string(existing), "\n") {
		switch {
		case strings.HasPrefix(l, prefix):
			old = l
		case l != "":
			kept = append(kept, l)
		}
	}
	if old == line {
		return false
	}
	if line != "" {
		kept = append([]string{line}, kept...)
	}
	if len(kept) == 0 {
		_ = os.Remove(WarnPath(fleetName, instanceName))
	} else {
		writeWarnFile(fleetName, instanceName, strings.Join(kept, "\n"))
	}
	if line != "" {
		flog.Warn("instance warning", "fleet", fleetName, "instance", instanceName, "warn", line)
	}
	return true
}

// ApplicationDir holds the small record of services and local clusters last
// seen in this instance. Like the creation log, it goes with the instance.
func ApplicationDir(fleetName, instance string) string {
	return filepath.Join(FleetDir(), "application", safeLogSegment(fleetName), safeLogSegment(instance))
}
