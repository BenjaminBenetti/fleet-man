package tui

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralmcp"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/agentfwd"
	"github.com/BenjaminBenetti/fleet-man/internal/codespaceerr"
	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/deps"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
	"github.com/BenjaminBenetti/fleet-man/internal/mic"
	"github.com/BenjaminBenetti/fleet-man/internal/output"
	"github.com/BenjaminBenetti/fleet-man/internal/portforward"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// ===========================================
// Model
// ===========================================

type model struct {
	st     *configutil.State
	config *configutil.Config
	err    error

	// pstate is the persisted snapshot pushed by the server's Watch stream;
	// runtime is the live sidecar (agent activity/stats/sessions/...) keyed by
	// "fleet/instance". The fleet-list rows render agent activity + CPU/mem
	// stats from runtime — the server owns those pollers now.
	pstate  *fleetgrpc.State
	runtime map[string]*fleetgrpc.InstanceRuntime

	// remoteMcpStatus is the latest outbound-MCP-gateway tunnel status pushed by
	// the server over Watch (connection state + the computed Public MCP URL). The
	// settings page renders it read-only; nil means "no status received yet".
	remoteMcpStatus *fleetgrpc.RemoteMcpStatus

	// serverVersion is the connected daemon's build version, learned from the
	// Hello handshake on each (re)connect (see serverInfoMsg). Empty until the
	// first connect, or for a dev-build daemon. Rendered in the header's
	// control-chain version string (see versionChain).
	serverVersion string

	// Fleet Armada: the registry of remote fleets (loaded from the LOCAL
	// daemon — see armada_client.go), the latest ping outcome per remote URL,
	// and whether the settings-page status-sweep tick is armed (guards against
	// stacking a second tick loop on settings re-entry).
	armadaRemotes   []configutil.ArmadaRemote
	armadaStatus    map[string]armadaStatus
	armadaTickArmed bool
	// armadaExplicitPing marks remotes the user just asked to ping (enter on
	// their settings row), so an unknown host key from THAT ping prompts —
	// the background status sweep never does.
	armadaExplicitPing map[string]bool

	// hostKeyPrompt is the pending ssh host-key decision (hostkey_prompt.go);
	// hostKeyDeclined remembers rejected remote|fingerprint pairs so
	// background reconnects don't re-ask.
	hostKeyPrompt   *hostKeyPrompt
	gitHostKeyQueue []*gitHostKeyMsg
	hostKeyDeclined map[string]bool

	// bootGateway/bootToken capture FLEET_GATEWAY/FLEET_TOKEN as they were at
	// startup, bootSSH captures FLEET_SSH, and bootServer captures FLEET_SERVER.
	// A runtime armada switch rewrites the env vars, so these preserve the boot
	// remote (and its token) as a dropdown entry the user can switch back to
	// even when it isn't registered.
	bootGateway string
	bootToken   string
	bootSSH     string
	bootServer  string

	// watchGen is the active Watch connection generation. The watch goroutine
	// stamps it on every event; an armada switch bumps it (bounceWatchStream),
	// so events still in flight from the OLD endpoint carry a stale gen and are
	// dropped instead of repopulating the just-switched caches.
	watchGen int

	// armadaConfigPending is set by a switch (which blanks m.config to defaults)
	// and cleared once the new daemon's config loads. The synchronous switch
	// reload can time out on a slow remote / local auto-spawn; this flag lets
	// the first post-switch Watch state push trigger a config refetch so the
	// settings page never lingers on the placeholder default config.
	armadaConfigPending bool

	// Page routing
	currentPage Page
	fleetPage   *fleetPage // persistent — has running state accessed by background message handlers

	spinner      spinner.Model
	agentSpinner spinner.Model   // pulse throbber rendered next to running agents' instance names
	creating     map[string]bool // "fleet/instance" keys currently being created
	// jobSteps is the step each in-flight provisioning job is on, by rtKey,
	// from the daemon's pushed ActiveJobs (job_steps.go). nil until the first
	// push, and against a daemon that predates it.
	jobSteps map[string]fleet.JobStep

	daemonRestarting bool // true while the settings "Restart daemon" action is in flight

	codespaceMachines         []codespaceMachine // available machine types (from GitHub API)
	codespaceFetchingMachines bool               // true while fetching machine types

	// Virtual microphone (mic.go): the provider's latest status report, and this
	// machine's capture devices for the settings selector (enumerated lazily).
	micStatus         mic.Status
	micDevices        []mic.Device
	micDevicesLoaded  bool
	micDevicesLoading bool
	micDevicesErr     string
	// micSources is the daemon's pushed set of attached microphone clients —
	// every machine with a provider on this daemon, with its capture devices —
	// which is what lets the selector offer microphones on OTHER machines. nil
	// until the first push (or against a daemon that predates it).
	micSources     *fleetgrpc.MicSources
	outputTargets  *fleetgrpc.OutputTargets
	outputStatus   output.Status
	outputRevision uint64

	// SSH-agent forwarding (sshagent.go): the provider's latest status report
	// while the TUI provides its agent to the current remote.
	agentStatus agentfwd.Status

	toolStatus []deps.ToolStatus // cached tool install statuses for settings page

	// daemonTools is the daemon host's build tools, for the fleetd rows of
	// Settings -> Tool Status. Fetched each time the page opens; nil until the
	// answer arrives (and after an armada switch).
	daemonTools *daemonToolStatus

	// Kubernetes connections (kube.go): the daemon's connections with their
	// health, pushed over Watch (nil until the first push, and after an armada
	// switch); the streamed tests and daemon-side logins in flight (or last
	// finished), by run key and connection id; the login plugin each
	// connection's context names, for Tool Status; and the daemon host's name.
	kubeClusters *fleetgrpc.KubeClusters
	kubeRuns     map[string]*kubeTestRun
	kubeLogins   map[string]*kubeLoginRun
	kubePlugins  map[string]kubePlugin
	kubeHost     string

	// automationStatus is the daemon's pushed automation status
	// (automation_login.go), by "fleet\x00agent"; nil until the first push
	// and after an armada switch.
	automationStatus map[string]*fleetgrpc.AutomationAgentStatus

	// Port forwarding
	portForwards *portforward.Manager // manages active port forward processes

	// activeBrowser records which instance the browser bound to a given
	// Chrome data dir is currently proxied to: data dir → "<fleet>/<instance>".
	// A data dir is shared across a fleet's instances (unless
	// MultipleBrowsersPerFleet), and a Chrome process can only be proxied to one
	// instance at a time, so a control-socket "open" for a different instance
	// must switch the browser over rather than forward the URL into the
	// wrong-proxied existing process. Populated on every successful browser open.
	activeBrowser map[string]string

	// Per-instance session state: discovery, expansion, last-active
	// session. All three are owned by the SessionStore so every read
	// or write is forced through an InstanceRef and cannot collide
	// across instances that share a session or group name.
	sessionStore *SessionStore

	// recentGroupLayouts stamps group-layout keys recorded ahead of session
	// discovery (a group minted from a layout preset records its layout the
	// moment the sessions are created, up to ~1s before the server's session
	// poll sees them). pruneSavedGroupsForInstance skips keys younger than
	// the grace window so a runtime push from that gap cannot delete the
	// just-recorded layout as "not live".
	recentGroupLayouts map[string]time.Time

	// Split pane mode: when fleet runs inside a host tmux session,
	// pressing enter opens the instance shell in a right-side pane
	// instead of suspending the TUI.
	inHostTmux bool // true when TMUX env var is set at startup

	// themeName is the active color theme (issue #251): a CLIENT preference
	// read from the LOCAL daemon's config, never from the fleet the TUI is
	// switched onto — see theme_client.go. Empty until resolved (Fleet look).
	// themeSaved is the last name known to be persisted locally, to revert to
	// when an asynchronous save fails.
	// themeSaving marks a local save in flight (remote TUIs; see selectTheme)
	// and themePicked that the user chose a theme this session, so a late
	// boot-time load can't overwrite it.
	themeName   string
	themeSaved  string
	themeSaving bool
	themePicked bool

	// Update check
	updateAvailable string // non-empty = new version tag from GitHub

	// Release notes overlay: shown once after an upgrade. When
	// releaseNotesVersion is non-empty the dialog is active and swallows
	// all key input until dismissed. See releasenotes.go.
	releaseNotesVersion string
	releaseNotesBody    string

	// Delegated-copy confirmation: an in-container `fc`/`fo` that touches a host
	// path is queued here until the human allows/denies it; copySessionAllow and
	// openSessionAllow remember instances the human cleared (for copies, and for
	// opens) for the lifetime of this TUI. See copyconfirm.go.
	pendingCopyConfirms []copyRequest
	copySessionAllow    map[string]bool
	openSessionAllow    map[string]bool

	// Pending exec after quit: after a successful update the TUI
	// quits, then Run() replaces the current process with the new
	// fleet binary via syscall.Exec so the new fleet is NOT nested
	// inside the old fleet process.
	pendingExecPath string
	pendingExecArgs []string

	message  string
	quitting bool
	width    int
	height   int
}

// needsDepsCheck reports whether the first-startup dependency check should
// run. "First startup" = the ~/.fleet/ dir doesn't exist. The check is a
// local-daemon concern — deps like docker/devcontainer/tmux only matter on
// the machine where fleetd runs — so it is skipped entirely for a remote
// endpoint (FLEET_GATEWAY / FLEET_SERVER), where no local daemon is spawned
// and ~/.fleet/ never appears.
func needsDepsCheck() bool {
	if fleetclient.IsRemote() {
		return false
	}
	_, err := os.Stat(fleetpaths.Dir())
	return os.IsNotExist(err)
}

// newModel creates and initialises the top-level model, including all
// page instances and their initial state.
func newModel() model {
	spinnerModel := spinner.New()
	spinnerModel.Spinner = spinner.Dot
	spinnerModel.Style = spinnerStyle

	agentSpinnerModel := spinner.New()
	agentSpinnerModel.Spinner = spinner.Spinner{
		Frames: []string{"·", "✦", "✻", "✶", "✻", "✦"},
		FPS:    time.Second / 4,
	}
	agentSpinnerModel.Style = agentWorkingStyle

	m := model{
		// Start from an EMPTY state, not nil: the boot reload below fails when
		// the daemon can't be reached (an unreachable FLEET_SSH / FLEET_GATEWAY
		// remote, an untrusted host key, …) and only records m.err — the fleet
		// page must still build (empty, with the error banner) rather than nil-
		// deref m.st.Fleets in buildRows.
		st:                 &configutil.State{},
		creating:           make(map[string]bool),
		runtime:            make(map[string]*fleetgrpc.InstanceRuntime),
		portForwards:       portforward.NewManager(),
		activeBrowser:      make(map[string]string),
		sessionStore:       NewSessionStore(),
		recentGroupLayouts: make(map[string]time.Time),
		spinner:            spinnerModel,
		agentSpinner:       agentSpinnerModel,
		inHostTmux:         os.Getenv("TMUX") != "",
		armadaStatus:       make(map[string]armadaStatus),
		armadaExplicitPing: make(map[string]bool),
		hostKeyDeclined:    make(map[string]bool),
		copySessionAllow:   make(map[string]bool),
		openSessionAllow:   make(map[string]bool),
		bootGateway:        os.Getenv(fleetclient.EnvGateway),
		bootToken:          os.Getenv(fleetclient.EnvToken),
		bootSSH:            os.Getenv(fleetclient.EnvSSH),
		bootServer:         os.Getenv(fleetclient.EnvServer),
	}

	// Create the fleet page (persistent — background handlers reference it)
	m.fleetPage = newFleetPage()
	m.currentPage = m.fleetPage

	// Unbind C-PPage/C-NPage from the host tmux so they pass through
	// to inner tmux sessions for session cycling. Bind Ctrl+Q/O to
	// close all split panes from any pane.
	if m.inHostTmux {
		bindHostSessionCycleKeys()
		bindHostCloseKeys()
		bindRefocusTUIKey()
		// Neutralise default split bindings so the user doesn't
		// accidentally open a host shell before selecting an instance.
		// These will be rebound to connect to the active instance
		// once a split pane is opened.
		unbindDefaultSplitKeys()
	}
	// On first-ever startup, check for required binaries and show results
	// if anything is missing.
	if needsDepsCheck() {
		result := deps.Check()
		if deps.HasMissing(result) {
			m.currentPage = newDepsCheckPage(result)
		}
	}

	m.reload()

	// A local TUI just fetched its own daemon's config, so the theme is in
	// hand: apply it before the first frame. A remote-booted TUI resolves it
	// asynchronously from the local daemon (Init → fetchThemeCmd) — its
	// m.config belongs to the remote.
	if !fleetclient.IsRemote() && m.config != nil {
		m.setTheme(m.config.ThemeSettings.Name)
		m.themeSaved = m.themeName
	}

	// Rehydrate saved pane layouts from disk so group restores after
	// a fleet restart use the exact geometry the user left behind,
	// then drop any layouts whose instance no longer exists.
	m.reconcileSavedGroups()
	m.pruneOrphanedSavedGroups()

	// Resume tracking any instances still in "creating" state from a previous session
	if m.st != nil {
		for fleetName, f := range m.st.Fleets {
			for _, instance := range f.Instances {
				if instance.Status == fleet.StatusCreating || instance.Status == fleet.StatusCloning {
					m.creating[fleetName+"/"+instance.Name] = true
				}
			}
		}
	}

	return m
}

// ===========================================
// State Management
// ===========================================

// reload refreshes state and config from disk and prunes stale
// expanded instances. It does NOT rebuild rows — the active page
// is responsible for that.
func (m *model) reload() {
	// Persisted state + config come from the server now (GetState/GetConfig), not
	// from reading state.json/config.json directly — the TUI no longer touches
	// the files the server owns. The Watch stream keeps m.st fresh between
	// reloads (see the stateChangedMsg handler).
	st, err := fetchStateLegacy()
	if err != nil {
		m.err = err
		return
	}

	config, err := fetchConfigLegacy()
	if err != nil {
		m.err = err
		return
	}

	m.st = st
	m.config = config
	m.err = nil
	syncAudioFromConfig(config)

	// (The control-socket listeners live on the server now — it owns every
	// running instance's socket and pushes browser.open as a Watch BrowserOpen
	// event; see watchBrowserOpenMsg.)

	// Auto-collapse expanded instances that are no longer running
	for _, ref := range m.sessionStore.ExpandedRefs() {
		if f, ok := st.Fleets[ref.Fleet]; ok {
			if instance, err := f.GetInstance(ref.Instance); err == nil && instance.Status == fleet.StatusRunning {
				continue
			}
		}
		m.sessionStore.CollapseAndForgetSessions(ref)
	}
}

// reconcileSavedGroups mirrors the server's persisted pane layouts into
// the fleet page's in-memory map. Called at startup (and after an armada
// switch) for the initial hydration, and again on every Watch state
// change so layouts written by another TUI connected to the same fleetd
// show up here without a restart (issue #158). Replace semantics: keys
// the server no longer has are dropped, so deletions propagate too.
//
// The one exception is the group currently open in this TUI's split:
// its outer tmux is the live source of truth for what THIS view shows,
// and overwriting its cache entry from the server would defeat
// saveCurrentGroupLayout's diff gate.
func (m *model) reconcileSavedGroups() {
	if m.st == nil || m.fleetPage == nil {
		return
	}
	fleetPage := m.fleetPage
	activeKey := ""
	if fleetPage.split.paneID != "" && !fleetPage.split.activeGroup.Empty() {
		activeKey = computeGroupKey(fleetPage.split.activeGroup.Ref.Fleet, fleetPage.split.activeGroup.Ref.Instance, fleetPage.split.activeGroup.GroupID)
	}
	for key := range fleetPage.savedGroups {
		if key == activeKey {
			continue
		}
		if _, ok := m.st.GroupLayouts[key]; !ok {
			delete(fleetPage.savedGroups, key)
		}
	}
	for stateKey, layout := range m.st.GroupLayouts {
		if stateKey == activeKey {
			continue
		}
		// Use the stateKey (fleetName/instanceName/groupID) directly as the
		// savedGroups map key to maintain instance isolation.
		fleetPage.savedGroups[stateKey] = savedGroup{
			GroupID:      layout.GroupID,
			FleetName:    layout.FleetName,
			InstanceName: layout.InstanceName,
			Sessions:     layout.Sessions,
			Layout:       layout.Layout,
			PaneCount:    layout.PaneCount,
		}
	}
}

// pruneSavedGroupsForInstance drops saved layout entries for the given
// instance whose group IDs no longer appear in the latest session
// discovery. Called after each successful discovery so the next restart
// doesn't resurrect layouts for groups the user has already deleted.
func (m *model) pruneSavedGroupsForInstance(ref InstanceRef) {
	if m.st == nil || m.fleetPage == nil || !ref.Valid() {
		return
	}
	sanitized := SanitizeSessionName(ref.Instance)
	sessions := m.sessionStore.Sessions(ref)
	if len(sessions) == 0 {
		return
	}
	live := make(map[string]bool)
	for _, s := range sessions {
		if gid, ok := parseGroupID(sanitized, s.Name); ok {
			live[gid] = true
		}
	}
	if len(live) == 0 {
		return
	}
	for key, savedLayout := range m.fleetPage.savedGroups {
		if savedLayout.FleetName != ref.Fleet || savedLayout.InstanceName != ref.Instance {
			continue
		}
		// A layout recorded moments ago (preset-backed creation) may predate
		// the discovery snapshot that is about to judge it; give the server's
		// session poll time to catch up before treating it as dead.
		if recordedAt, ok := m.recentGroupLayouts[key]; ok {
			if time.Since(recordedAt) < groupLayoutPruneGrace {
				continue
			}
			delete(m.recentGroupLayouts, key)
		}
		if !live[savedLayout.GroupID] {
			delete(m.fleetPage.savedGroups, key)
			delete(m.st.GroupLayouts, key)
			_ = deleteGroupLayoutRemote(savedLayout.FleetName, savedLayout.InstanceName, savedLayout.GroupID)
		}
	}
}

// groupLayoutPruneGrace is how long a freshly recorded group layout is immune
// from pruning while the server's ~1s session poll catches up to sessions the
// TUI just created.
const groupLayoutPruneGrace = 15 * time.Second

// recordPresetGroupLayout persists the saved-group snapshot for a group just
// minted from a layout preset — the same bookkeeping saveCurrentGroupLayout
// does for a live split — so opening the new session restores the preset's
// pane geometry and session-to-pane mapping.
func (m *model) recordPresetGroupLayout(msg presetSessionsCreatedMsg) {
	key := computeGroupKey(msg.ref.Fleet, msg.ref.Instance, msg.groupID)
	m.fleetPage.savedGroups[key] = savedGroup{
		GroupID:      msg.groupID,
		FleetName:    msg.ref.Fleet,
		InstanceName: msg.ref.Instance,
		Sessions:     msg.sessions,
		Layout:       msg.layout,
		PaneCount:    len(msg.sessions),
	}
	m.recentGroupLayouts[key] = time.Now()

	if m.st == nil {
		return
	}
	if m.st.GroupLayouts == nil {
		m.st.GroupLayouts = make(map[string]configutil.GroupLayout)
	}
	layout := configutil.GroupLayout{
		GroupID:      msg.groupID,
		FleetName:    msg.ref.Fleet,
		InstanceName: msg.ref.Instance,
		Sessions:     msg.sessions,
		Layout:       msg.layout,
		PaneCount:    len(msg.sessions),
	}
	m.st.GroupLayouts[key] = layout
	_ = setGroupLayoutRemote(layout)
}

// migrateRenamedSession rewrites the in-memory references that pointed at a
// just-renamed session so they track the new name. Renaming a grouped session
// changes the group ID, reprefixing every session in the group; without this
// migration the old group ID lingers in savedGroups (and gets re-persisted by
// the layout tick because activeGroup still names it), resurfacing as a
// duplicate row on the next TUI start and stranding the split on a session
// that no longer exists. Only called for a successful rename.
func (m *model) migrateRenamedSession(msg sessionRenamedMsg) {
	if m.fleetPage == nil || !msg.ref.Valid() {
		return
	}
	fleetPage := m.fleetPage
	sanitized := SanitizeSessionName(msg.ref.Instance)

	if msg.oldGroupID != "" {
		oldPrefix := sanitized + groupSep + msg.oldGroupID
		newPrefix := sanitized + groupSep + msg.newGroupID
		m.migrateSavedGroup(msg.ref, msg.oldGroupID, msg.newGroupID, oldPrefix, newPrefix)

		if fleetPage.split.activeGroup == (ActiveGroup{Ref: msg.ref, GroupID: msg.oldGroupID}) {
			fleetPage.split.activeGroup.GroupID = msg.newGroupID
			if fleetPage.split.paneID != "" {
				unbindHostSplitKeys()
				bindHostSplitKeys(msg.ref.Key(), msg.newGroupID)
			}
		}
		if fleetPage.split.ref == msg.ref && sessionInGroup(sanitized, fleetPage.split.session, msg.oldGroupID) {
			fleetPage.split.session = newPrefix + fleetPage.split.session[len(oldPrefix):]
		}
		if last, ok := m.sessionStore.LastActive(msg.ref); ok && last.groupID == msg.oldGroupID {
			last.groupID = msg.newGroupID
			if sessionInGroup(sanitized, last.sessionName, msg.oldGroupID) {
				last.sessionName = newPrefix + last.sessionName[len(oldPrefix):]
			}
			m.sessionStore.SetLastActive(msg.ref, last)
		}
		return
	}

	// Ungrouped rename: the pseudo group ID equals the session name, so the
	// active group and last-active entry track the name directly.
	if fleetPage.split.ref == msg.ref && fleetPage.split.session == msg.oldName {
		fleetPage.split.session = msg.newName
	}
	if fleetPage.split.activeGroup == (ActiveGroup{Ref: msg.ref, GroupID: msg.oldName}) {
		fleetPage.split.activeGroup.GroupID = msg.newName
	}
	if last, ok := m.sessionStore.LastActive(msg.ref); ok && last.sessionName == msg.oldName {
		last.sessionName = msg.newName
		if last.groupID == msg.oldName {
			last.groupID = msg.newName
		}
		m.sessionStore.SetLastActive(msg.ref, last)
	}
}

// migrateSavedGroup re-keys a persisted group layout from oldGroupID to
// newGroupID, rewriting the group ID and the session-name prefixes, and
// mirrors the move into state.json and the server. A no-op when no saved
// layout exists for the old group ID.
func (m *model) migrateSavedGroup(ref InstanceRef, oldGroupID, newGroupID, oldPrefix, newPrefix string) {
	oldKey := computeGroupKey(ref.Fleet, ref.Instance, oldGroupID)
	sg, ok := m.fleetPage.savedGroups[oldKey]
	if !ok {
		return
	}
	sanitized := SanitizeSessionName(ref.Instance)
	sessions := make([]string, len(sg.Sessions))
	for i, name := range sg.Sessions {
		if sessionInGroup(sanitized, name, oldGroupID) {
			sessions[i] = newPrefix + name[len(oldPrefix):]
		} else {
			sessions[i] = name
		}
	}
	sg.GroupID = newGroupID
	sg.Sessions = sessions

	delete(m.fleetPage.savedGroups, oldKey)
	newKey := computeGroupKey(ref.Fleet, ref.Instance, newGroupID)
	m.fleetPage.savedGroups[newKey] = sg

	if m.st != nil && m.st.GroupLayouts != nil {
		delete(m.st.GroupLayouts, oldKey)
		m.st.GroupLayouts[newKey] = configutil.GroupLayout{
			GroupID:      sg.GroupID,
			FleetName:    sg.FleetName,
			InstanceName: sg.InstanceName,
			Sessions:     sg.Sessions,
			Layout:       sg.Layout,
			PaneCount:    sg.PaneCount,
		}
	}
	_ = deleteGroupLayoutRemote(ref.Fleet, ref.Instance, oldGroupID)
	_ = setGroupLayoutRemote(configutil.GroupLayout{
		GroupID:      sg.GroupID,
		FleetName:    sg.FleetName,
		InstanceName: sg.InstanceName,
		Sessions:     sg.Sessions,
		Layout:       sg.Layout,
		PaneCount:    sg.PaneCount,
	})
}

// pruneOrphanedSavedGroups drops saved layout entries whose instance no
// longer exists in state (e.g. the instance was deleted while fleet
// wasn't running). Called once at startup.
func (m *model) pruneOrphanedSavedGroups() {
	if m.st == nil || m.fleetPage == nil {
		return
	}
	live := make(map[string]bool)
	for name, f := range m.st.Fleets {
		for _, instance := range f.Instances {
			live[name+"/"+instance.Name] = true
		}
	}
	for key, savedLayout := range m.fleetPage.savedGroups {
		if !live[savedLayout.FleetName+"/"+savedLayout.InstanceName] {
			delete(m.fleetPage.savedGroups, key)
			delete(m.st.GroupLayouts, key)
			_ = deleteGroupLayoutRemote(savedLayout.FleetName, savedLayout.InstanceName, savedLayout.GroupID)
		}
	}
}

// ===========================================
// Helpers
// ===========================================

// firstFleetRepo returns the "owner/repo" string for the first fleet's
// remote URL, or "" if no fleets exist. Used to query GitHub APIs.
// file:// template fleets are skipped: a local path has no GitHub repo.
func (m *model) firstFleetRepo() string {
	if m.st == nil {
		return ""
	}
	for _, f := range m.st.Fleets {
		if f.Remote != "" && !fleet.IsTemplateRemote(f.Remote) {
			return repoFromRemote(f.Remote)
		}
	}
	return ""
}

// ===========================================
// Session Discovery
// ===========================================

// refreshInstanceSessions refreshes the given ref's session list from the
// server runtime (the server polls tmux for every running instance). It runs
// synchronously and returns nil — kept returning a tea.Cmd so the (now
// runtime-sourced) call sites after split-pane creation / group switching /
// session ops stay unchanged.
func (m *model) refreshInstanceSessions(ref InstanceRef) tea.Cmd {
	m.refreshSessionsFromRuntime(ref)
	return nil
}

// ===========================================
// Bubbletea Lifecycle
// ===========================================

// Init returns the initial set of commands for the program.
func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		m.agentSpinner.Tick,
		layoutTickCmd(),
		checkUpdateCmd(),
		updateCheckPollCmd(),
		checkReleaseNotesCmd(m.lastSeenVersion()),
		forceRepaintCmd(),
		// Live container status AND tmux session discovery are the server's job
		// now: it probes live status on the Watch subscribe edge + every 60s and
		// polls sessions ~1s, pushing both via Watch (StateChanged / RuntimeChanged).
		// The TUI renders sessions from the cached runtime — no client-side polling.
		// browser.open from in-container senders arrives as a Watch BrowserOpen
		// event (the server owns the control sockets); see watchBrowserOpenMsg.
		m.currentPage.Init(&m),
		// The armada registry feeds the main-page selector dropdown, so it
		// loads at boot, not just when the settings page opens.
		fetchArmadaCmd(),
		armadaRecheckCmd(),
	}
	if fleetclient.IsRemote() {
		// The theme lives on the LOCAL daemon; a remote-booted TUI's config
		// is the remote's, so fetch the preference separately.
		cmds = append(cmds, fetchThemeCmd())
	}
	if len(m.creating) > 0 {
		cmds = append(cmds, pollCreatingCmd())
	}
	// Auto-fetch codespace machine types from the first fleet's repo
	if repo := m.firstFleetRepo(); repo != "" {
		m.codespaceFetchingMachines = true
		cmds = append(cmds, fetchCodespaceMachinesCmd(repo))
	}
	return tea.Batch(cmds...)
}

// Update handles a single Bubbletea message. Shared-only messages are
// handled here and returned early. Mixed messages handle their shared
// part then fall through. Everything else is forwarded to the active page.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// 0a. Resume after an execProcess child exited. bubbletea's
	// RestoreTerminal does not re-enable mouse tracking, so re-assert it
	// here, then dispatch the wrapped message through Update unchanged so
	// callers see the same behaviour as a bare tea.ExecProcess callback.
	// See execProcess / issue #88.
	if resume, ok := msg.(resumeMsg); ok {
		var next tea.Model = m
		var cmd tea.Cmd
		if resume.inner != nil {
			next, cmd = m.Update(resume.inner)
		}
		return next, tea.Batch(tea.EnableMouseCellMotion, cmd)
	}

	// 0. Mouse — left-button press moves the cursor to the clicked row
	// (on the fleet list and settings pages) and is then translated to
	// a key event so existing keyboard handlers do the rest: clicks on
	// instance rows fire Space (expand/collapse sessions), every other
	// click fires Enter. The wheel scrolls the settings viewport. Other
	// mouse events are dropped outside the workflow editor, which handles
	// the complete press/drag/release gesture.
	if mouseMsg, ok := msg.(tea.MouseMsg); ok {
		if page, ok := m.currentPage.(*fleetPage); ok && page.mode == viewWorkflow {
			if m.releaseNotesShowing() || m.hostKeyPromptShowing() || m.copyConfirmShowing() {
				return m, nil
			}
			cmd := page.workflowMouse(&m, mouseMsg)
			return m, cmd
		}
		// Mouse wheel scrolls the settings viewport directly.
		if mouseMsg.Button == tea.MouseButtonWheelUp || mouseMsg.Button == tea.MouseButtonWheelDown {
			if page, ok := m.currentPage.(*settingsPage); ok && !page.editing && page.kubeDialog == nil {
				const wheelStep = 3
				if mouseMsg.Button == tea.MouseButtonWheelUp {
					page.scrollOffset -= wheelStep
				} else {
					page.scrollOffset += wheelStep
				}
				if page.scrollOffset < 0 {
					page.scrollOffset = 0
				}
			}
			return m, nil
		}
		if mouseMsg.Action == tea.MouseActionPress && mouseMsg.Button == tea.MouseButtonLeft {
			synthesizedKey := tea.KeyMsg{Type: tea.KeyEnter}
			hit := false
			switch page := m.currentPage.(type) {
			case *fleetPage:
				y := mouseMsg.Y + page.listClip
				// The Armada selector lives ON the list box's top border line;
				// a click inside the label's column span opens the dropdown by
				// synthesizing the same `A` key the keyboard path uses.
				if page.mode == viewNormal && page.armadaSel.y >= 0 && y == page.armadaSel.y &&
					mouseMsg.X >= page.armadaSel.x0 && mouseMsg.X < page.armadaSel.x1 {
					synthesizedKey = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}}
					hit = true
					break
				}
				if page.mode == viewNormal && page.listRowY >= 0 {
					idx := y - page.listRowY
					switch {
					case idx < 0 || idx >= len(page.rows):
						// outside the row list
					case mouseMsg.X >= prStatusClickColumn &&
						m.width-5 > instanceStatusCol &&
						len(m.rowInlinePRRefs(page.rows[idx])) > 0:
						// Clicking the inline PR status (the right of a child row, past
						// the label) selects it and opens the PR — Enter is synthesized
						// into the tag-selected path. The width guard skips the click
						// when the terminal is too narrow for the PR status to have
						// rendered (it would otherwise be truncated off-screen).
						page.cursor = idx
						page.armadaSel.focused = false
						page.rightSelected = true
						hit = true
					case page.rows[idx].kind == rowFleetHeader &&
						page.rows[idx].toggleX1 > page.rows[idx].toggleX0 &&
						mouseMsg.X >= page.rows[idx].toggleX0 && mouseMsg.X < page.rows[idx].toggleX1:
						// Clicking the ⟳/☰ button on a fleet
						// header toggles that fleet's automation mode (issue #188),
						// synthesizing the same `m` the keyboard path uses — rather
						// than collapsing the fleet like a click elsewhere on the row.
						page.cursor = idx
						page.armadaSel.focused = false
						page.rightSelected = false
						synthesizedKey = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}}
						hit = true
					case page.rows[idx].selectable():
						page.cursor = idx
						// Clicking a row takes focus off the Armada selector, so
						// the synthesized Space/Enter acts on the clicked row
						// rather than (re)opening the dropdown.
						page.armadaSel.focused = false
						page.rightSelected = false
						hit = true
						if page.rows[idx].kind == rowInstance {
							synthesizedKey = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
						}
					}
				}
			case *settingsPage:
				// The add-flow consumes typed input through the shared text
				// input (like editing); a click must not jump the cursor and
				// synthesize Enter into the middle of that state machine.
				if !page.editing && !page.showKeybindings && page.armadaAddStage == armadaAddNone && page.kubeDialog == nil {
					items := page.visibleItems(&m)
					for i, id := range items {
						y, ok := page.itemRowYs[id]
						if !ok {
							continue
						}
						rowHeight := page.itemHeights[id]
						if rowHeight <= 0 {
							rowHeight = 1
						}
						if mouseMsg.Y >= y && mouseMsg.Y < y+rowHeight {
							// Moving the cursor by mouse disarms a remote row's
							// [ delete ] button, exactly like keyboard up/down,
							// so a click never lands on a pre-armed confirm.
							if i != page.cursor {
								page.armadaDeleteFocused = false
								page.armadaDeleteConfirm = false
								page.armadaAgentFocused = false
								page.resetKubeRowFocus()
							}
							page.cursor = i
							hit = true
							break
						}
					}
				}
			}
			if !hit {
				return m, nil
			}
			msg = synthesizedKey
		} else {
			return m, nil
		}
	}

	// 1. Window size (shared)
	if windowSize, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = windowSize.Width
		m.height = windowSize.Height
	}

	// 2. Always update spinners
	var statusSpinCmd tea.Cmd
	m.spinner, statusSpinCmd = m.spinner.Update(msg)
	var agentSpinCmd tea.Cmd
	m.agentSpinner, agentSpinCmd = m.agentSpinner.Update(msg)
	spinCmd := tea.Batch(statusSpinCmd, agentSpinCmd)

	// 2.5 Release notes overlay — while shown it swallows all key input:
	// any key dismisses it (and persists the version) and is NOT
	// forwarded to the active page, so e.g. 'q' won't quit the app.
	if m.releaseNotesShowing() {
		if _, ok := msg.(tea.KeyMsg); ok {
			m.dismissReleaseNotes()
			return m, spinCmd
		}
	}

	// 2.5 ssh host-key prompt — while an unknown host key awaits the user's
	// decision it swallows all key input (accept/reject resolve it). See
	// hostkey_prompt.go.
	if m.hostKeyPromptShowing() {
		if key, ok := msg.(tea.KeyMsg); ok {
			return m, tea.Batch(spinCmd, m.resolveHostKeyPrompt(key.String()))
		}
	}

	// 2.6 Delegated-copy confirmation — while a host-touching `fc` is pending it
	// swallows all key input: allow/deny resolves it, every other key is ignored
	// so it can't fall through to the active page. See copyconfirm.go.
	if m.copyConfirmShowing() {
		if key, ok := msg.(tea.KeyMsg); ok {
			return m, tea.Batch(spinCmd, m.resolveCopyConfirm(key.String()))
		}
	}

	// 3. Shared-only messages — return early
	switch msg := msg.(type) {
	case stateChangedMsg:
		// Drop events from a superseded connection (an armada switch bumped the
		// generation): applying the old endpoint's snapshot would repaint the
		// fleet we just switched away from over the new one's caches.
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// Read-path flip: the server's persisted snapshot drives the render
		// model. Convert to the legacy *configutil.State the views still read
		// from, and rebuild the row list. A StateChanged only fires on an actual
		// change (the hub diffs it), so this is not per-tick churn.
		m.pstate = msg.state
		if msg.state != nil {
			m.st = protoconv.StateFromProto(msg.state)
			// Pull pane layouts written by other TUIs on the same daemon
			// into the local cache before rebuilding rows (which render
			// group sizes from it) — see issue #158.
			m.reconcileSavedGroups()
			if m.fleetPage != nil {
				m.fleetPage.buildRows(&m)
			}
		}
		// A Log in action waiting for the instance it created opens its
		// login once that runs.
		var loginCmd tea.Cmd
		if m.fleetPage != nil {
			loginCmd = m.fleetPage.checkPendingLogin(&m)
		}
		// The new daemon is answering: if a switch's synchronous config reload
		// failed (slow endpoint), refetch config now so it isn't stuck on the
		// placeholder default. Fires once per switch.
		if m.armadaConfigPending {
			m.armadaConfigPending = false
			return m, tea.Batch(spinCmd, loginCmd, reloadConfigCmd(m.watchGen))
		}
		return m, tea.Batch(spinCmd, loginCmd)

	case runtimeChangedMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// Cache the live runtime (merge by key), then refresh every expanded
		// instance's session list from it — the server polls tmux for all running
		// instances (~1s) and pushes it here, replacing the TUI's old client-side
		// session-discovery loop. Rebuild rows so the live data (agent activity,
		// stats, session list) renders.
		for _, r := range msg.runtime {
			m.runtime[rtKey(r.GetFleet(), r.GetInstance())] = r
		}
		for _, ref := range m.sessionStore.ExpandedRefs() {
			m.refreshSessionsFromRuntime(ref)
		}
		m.sessionStore.PruneStaleLastActive()
		if m.fleetPage != nil {
			m.fleetPage.buildRows(&m)
			// On the same ~1s cadence the old session-discovery tick ran on:
			// keep the split-pane layout snapshot honest against tmux-binding
			// mutations, and detect panes the user closed via an outer-tmux
			// binding (which bypasses fleet's handlers).
			fp := m.fleetPage
			if fp.split.paneID != "" && !fp.split.activeGroup.Empty() && splitOpen() {
				fp.saveCurrentGroupLayout(&m)
			}
			if fp.split.paneID != "" && !splitOpen() {
				unbindHostSplitKeys()
				fp.clearSplit()
			}
		}
		return m, spinCmd

	case watchBrowserOpenMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// An in-container sender (e.g. a `fleet launch` TUI) asked the host to
		// open a URL; the server resolved it and pushed it over Watch. Open it in
		// the proxied local browser for the originating instance.
		if msg.url != "" && msg.fleet != "" && msg.instance != "" {
			return m, tea.Batch(spinCmd, m.openControlBrowserCmd(msg.fleet+"/"+msg.instance, msg.url))
		}
		return m, spinCmd

	case watchFileCopyMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// An in-container `fleet copy` (fc) delegated a copy to this TUI. A copy
		// that touches a host path is gated behind a confirmation (unless the
		// instance is session-allowed); one purely between instances runs straight
		// away. See copyconfirm.go.
		if msg.fleet == "" || msg.instance == "" || msg.src == "" {
			return m, spinCmd
		}
		cmd := m.requestCopy(copyRequest{fleet: msg.fleet, instance: msg.instance, src: msg.src, dst: msg.dst, open: msg.open})
		return m, tea.Batch(spinCmd, cmd)

	case fileCopyDoneMsg:
		m.message = msg.statusLine()
		return m, spinCmd

	case remoteMcpStatusMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// The server pushed the current remote-MCP tunnel status (connection
		// state + computed Public MCP URL). Cache it for the settings page to
		// render; a redraw picks it up on the next frame.
		m.remoteMcpStatus = msg.status
		return m, spinCmd

	case daemonToolsMsg:
		m.handleDaemonToolsMsg(msg)
		return m, spinCmd

	case kubeClustersMsg:
		return m, tea.Batch(spinCmd, m.handleKubeClustersMsg(msg))

	case automationStatusMsg:
		m.handleAutomationStatusMsg(msg)
		return m, spinCmd

	case loginSessionMsg:
		return m, tea.Batch(spinCmd, m.handleLoginSessionMsg(msg))

	case kubeTestMsg:
		return m, tea.Batch(spinCmd, m.handleKubeTestMsg(msg))

	case kubeLoginMsg:
		return m, tea.Batch(spinCmd, m.handleKubeLoginMsg(msg))

	case kubeSavedMsg:
		return m, tea.Batch(spinCmd, m.handleKubeSavedMsg(msg))

	case kubeRemovedMsg:
		return m, tea.Batch(spinCmd, m.handleKubeRemovedMsg(msg))

	case kubePluginsMsg:
		m.handleKubePluginsMsg(msg)
		return m, spinCmd

	case micSourcesMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		m.micSources = msg.sources
		m.adoptMicSettings(msg.sources.GetSettings())
		return m, spinCmd

	case activeJobsMsg:
		if msg.gen == m.watchGen {
			m.jobSteps = jobStepsFrom(msg.jobs)
		}
		return m, spinCmd

	case outputTargetsMsg:
		if msg.gen == m.watchGen && msg.targets.GetRevision() >= m.outputRevision {
			m.outputRevision = msg.targets.GetRevision()
			m.outputTargets = msg.targets
			m.adoptOutputSettings(msg.targets.GetSettings())
		}
		return m, spinCmd

	case outputStatusMsg:
		outputCtl.mu.Lock()
		if msg.gen == outputCtl.gen {
			m.outputStatus = msg.status
		}
		outputCtl.mu.Unlock()
		return m, spinCmd

	case serverInfoMsg:
		if msg.gen != m.watchGen {
			return m, spinCmd
		}
		// Revisions belong to a daemon lifetime; the new Watch's initial
		// snapshot is authoritative after reconnecting to a restarted daemon.
		m.outputRevision = 0
		// The daemon's version learned at (re)connect; render it in the header's
		// control-chain version string.
		m.serverVersion = msg.serverVersion
		// A (re)connect is when the daemon may have changed under us — notably
		// an in-place update of one that predated the Mic RPC, whose provider
		// gave up as "unsupported". Converge again; a no-op when one is running.
		syncAudioFromConfig(m.config)
		return m, spinCmd

	case watchErrMsg:
		// The watcher reconnects on its own. The one connect failure worth
		// acting on here is an unknown ssh host key for the connection this TUI
		// is on (boot with FLEET_SSH, a switch, a reconnect): ask the user once.
		if url := currentSSHURL(); url != "" {
			m.offerHostKey(url, msg.err, hostKeyOriginConnect)
		}
		return m, spinCmd

	case watchClosedMsg:
		// A dropped stream is reconnected by the watcher; nothing to do.
		return m, spinCmd

	case hostKeyTrustedMsg:
		return m, tea.Batch(spinCmd, m.handleHostKeyTrusted(msg))

	case *gitHostKeyMsg:
		m.gitHostKeyQueue = append(m.gitHostKeyQueue, msg)
		m.showNextGitHostKey()
		return m, spinCmd

	case gitHostKeyClosedMsg:
		if m.hostKeyPrompt != nil && m.hostKeyPrompt.git == msg.prompt {
			m.hostKeyPrompt = nil
		}
		m.showNextGitHostKey()
		return m, spinCmd

	case armadaLoadedMsg, armadaRecheckMsg, armadaPingTickMsg, armadaPingResultMsg,
		armadaTestResultMsg, armadaSaveResultMsg, armadaSwitchedMsg,
		armadaConfigLoadedMsg:
		// Fleet Armada messages are model-level: the registry and per-remote
		// statuses outlive page switches (the main-page selector needs them
		// too), so they are not forwarded to the active page.
		return m, tea.Batch(spinCmd, m.handleArmadaMsg(msg))

	case themeLoadedMsg, themeSavedMsg:
		// Theme messages are model-level too: the look outlives page switches.
		return m, tea.Batch(spinCmd, m.handleThemeMsg(msg))

	case updateCheckMsg:
		if msg.latestVersion != "" {
			m.updateAvailable = msg.latestVersion
		}
		return m, spinCmd

	case updateCheckTickMsg:
		// Re-check for updates and re-arm the periodic tick so users who
		// leave fleet open get notified about releases published mid-session.
		return m, tea.Batch(spinCmd, checkUpdateCmd(), updateCheckPollCmd())

	case releaseNotesMsg:
		// Only surface the overlay when there's an actual body to show;
		// an empty message means dev build, already seen, or fetch error.
		if msg.version != "" && strings.TrimSpace(msg.body) != "" {
			m.releaseNotesVersion = msg.version
			m.releaseNotesBody = msg.body
		}
		return m, spinCmd

	case updateInstalledMsg:
		if msg.err != nil {
			m.message = fmt.Sprintf("Update failed: %v", msg.err)
			return m, spinCmd
		}
		// Installer succeeded. Record the new binary, quit the TUI,
		// and let Run() syscall.Exec into it — replacing the current
		// process so the new fleet is NOT nested inside the old one.
		m.pendingExecPath = msg.path
		m.pendingExecArgs = msg.args
		m.quitting = true
		return m, tea.Quit

	case daemonRestartedMsg:
		m.daemonRestarting = false
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to restart daemon: %v", msg.err)
		} else {
			m.message = "Fleet daemon restarted"
		}
		return m, spinCmd

	case micStatusMsg:
		// Drop a superseded provider's reports (see micCtl.gen): its parting
		// "connecting" must not clear the badge of the provider that replaced it.
		if msg.gen == micGen() {
			m.micStatus = msg.status
		}
		return m, spinCmd

	case agentStatusMsg:
		// Same generation rule as the microphone's.
		if msg.gen == agentGen() {
			m.agentStatus = msg.status
		}
		return m, spinCmd

	case micDevicesMsg:
		m.micDevicesLoading = false
		m.micDevicesErr = ""
		if msg.err != nil {
			// Keep the list we had: a sound server that is momentarily wedged
			// must not turn the user's real device into "not found here". And
			// micDevicesLoaded is NOT set by a failure: with no earlier list
			// that would claim "not found here" about a device we never looked
			// for, and block the retry that the next key press should get.
			m.micDevicesErr = msg.err.Error()
			if mic.IsNoTool(msg.err) {
				m.micDevicesErr = mic.Describe(msg.err)
			}
			return m, spinCmd
		}
		m.micDevicesLoaded = true
		m.micDevices = msg.devices
		// A successful listing proves this machine can record. If the provider
		// gave up earlier for lack of a recorder, this is the moment to retry.
		syncAudioFromConfig(m.config)
		return m, spinCmd

	case codespaceMachinesFetchedMsg:
		m.codespaceFetchingMachines = false
		if msg.err != nil {
			return m, spinCmd
		}
		m.codespaceMachines = msg.machines
		if m.config != nil && m.config.CodespacesSettings.Machine == "" && len(m.codespaceMachines) > 0 {
			m.config.CodespacesSettings.Machine = m.codespaceMachines[0].Name
			_ = setConfigRemote(m.config)
		}
		return m, spinCmd

	case forceRepaintTickMsg:
		// Scrub artifacts left by outer-tmux pane resizes without
		// flicker, AND self-heal a stale window size. We emit a
		// synthetic WindowSizeMsg carrying the *actual* current pty
		// dimensions (read via ioctl, exactly what bubbletea's own
		// SIGWINCH handler reads) rather than the cached m.width/
		// m.height.
		//
		// Why the live read matters: opening/closing sessions and
		// restoring layouts fires a burst of pane resizes, and SIGWINCH
		// does not queue — the burst coalesces, so bubbletea can read
		// the pty at an intermediate moment and never get a fresh
		// signal for the final settled geometry. That left m.width
		// stale (too wide), so the TUI rendered lines wider than the
		// pane and tmux wrapped them — garbled output that only a
		// manual divider drag (a fresh SIGWINCH) corrected. Reading the
		// true size here recovers within one tick with no manual drag.
		// When the size is unchanged this is a pure repaint.
		//
		// The repaint itself: the WindowSizeMsg invalidates bubbletea's
		// per-line cache; on the next flush every tracked line is
		// rewritten with EraseLineRight appended, scrubbing stale chars
		// inside the TUI's bounds. The trailing EraseScreenBelow escape
		// that View() tacks onto the last line then clears everything
		// beneath the TUI — and because that escape is part of the view
		// string, the clear lands in the same atomic buffer flush as
		// the redraw, so the terminal never sees a blank frame (unlike
		// tea.ClearScreen which writes the erase ahead of the next
		// render tick).
		w, h := currentTermSize()
		if w == 0 || h == 0 {
			w, h = m.width, m.height
		}
		return m, tea.Batch(
			spinCmd,
			func() tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} },
			forceRepaintCmd(),
		)
	}

	// 4. Mixed messages — handle shared part, then forward to page
	var extraCmds []tea.Cmd
	switch msg := msg.(type) {
	case layoutTickMsg:
		// Fast outer-tmux layout poll. Snapshots the active group's
		// layout into savedGroups every 250ms so Ctrl+Q / Ctrl+O — which
		// kill panes via an outer tmux binding that bypasses fleet —
		// can't race ahead of the save. The diff gate makes idle ticks
		// free. Always reschedule so the tick keeps firing.
		fleetPage := m.fleetPage
		if fleetPage != nil && fleetPage.split.paneID != "" && !fleetPage.split.activeGroup.Empty() && splitOpen() {
			fleetPage.saveCurrentGroupLayout(&m)
		}
		extraCmds = append(extraCmds, layoutTickCmd())

	case operationDoneMsg:
		if msg.instance == "" && m.fleetPage != nil {
			// A fleet's removal ended, on whichever page: what the daemon
			// still lists shows again (removingFleets).
			delete(m.fleetPage.removingFleets, msg.fleet)
		}
		m.reload()
		if msg.err != nil {
			m.message = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.message = msg.message
		}

	case instanceCreateErrMsg:
		// The dispatch (or the server's pre-create) failed, so there is no
		// half-created record for the client to annotate — the server owns
		// failure status for any record it did create. Just clear the optimistic
		// "creating" marker, refresh, and surface the error.
		key := msg.fleet + "/" + msg.instance
		delete(m.creating, key)
		// A Log in action waiting for this instance waits no more.
		if m.fleetPage.pendingLoginFor(msg.fleet, msg.instance) != nil {
			m.fleetPage.pendingLogin = nil
		}
		m.reload()
		// A Kubernetes create refused with a code (no room under the
		// connection's quotas) gets the recovery dialog, unless another
		// dialog opened meanwhile.
		if msg.cluster != "" && m.fleetPage != nil && m.fleetPage.mode == viewNormal &&
			m.fleetPage.openKubeRecoveryForRefusal(msg.fleet, msg.cluster, msg.err) {
			m.message = ""
			break
		}
		m.message = fmt.Sprintf("Failed to create %s: %v", key, msg.err)

	case splitPaneMsg:
		// err and paneID are independent: a restoreGroupCmd run can
		// partially succeed (some splits OK, some failed after retries),
		// in which case both are set — show the error AND wire up the
		// panes that did make it.
		fleetPage := m.fleetPage
		if !fleetPage.finishGroupRestore(msg.restoreSeq) {
			break
		}
		if msg.err != nil {
			m.message = fmt.Sprintf("failed to do tmux split pane: %v", msg.err)
		}
		if msg.paneID != "" {
			// splitOpenedAt/splitViaRestore are retained for the layout-snapshot
			// bookkeeping in clearSplit (the per-session event log moved to the
			// server, which owns ~/.fleet/fleet.log).
			fleetPage.split.openedAt = time.Now()
			fleetPage.split.viaRestore = msg.restoreSeq != 0
			fleetPage.split.paneID = msg.paneID
			fleetPage.split.ref = msg.ref
			fleetPage.split.session = msg.session
			fleetPage.split.activeGroup = ActiveGroup{Ref: msg.ref, GroupID: msg.groupID}
			m.sessionStore.SetLastActive(msg.ref, lastSession{sessionName: msg.session, groupID: msg.groupID})
			bindHostSplitKeys(msg.ref.Key(), splitBindGroupID(msg.ref.Instance, msg.session, msg.groupID))
			extraCmds = append(extraCmds, m.refreshInstanceSessions(msg.ref))
		}

	case sessionCreatedMsg:
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to create session: %v", msg.err)
		} else {
			m.message = "Session created"
		}
		// The new session appears on the next ~1s runtime tick; nudge from the
		// current runtime cache so the list reflects what's already known.
		m.refreshSessionsFromRuntime(msg.ref)

	case shipStartedMsg:
		m.handleShipStarted(msg)

	case presetSessionsCreatedMsg:
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to create session: %v", msg.err)
		} else {
			m.message = fmt.Sprintf("Session %s created (%s)", msg.groupID, paneCountLabel(len(msg.sessions)))
			m.recordPresetGroupLayout(msg)
		}
		m.refreshSessionsFromRuntime(msg.ref)

	case sessionRenamedMsg:
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to rename session: %v", msg.err)
		} else {
			m.message = fmt.Sprintf("Renamed session %s → %s", msg.oldName, msg.newName)
			m.migrateRenamedSession(msg)
		}
		// Refresh the discovery cache but skip pruning: the runtime cache
		// may still contain old session names until the next poll, so
		// pruneSavedGroupsForInstance would incorrectly treat the newly
		// re-keyed group as not-live and delete it. The next periodic
		// runtime update will prune any truly dead groups.
		if msg.ref.Valid() && m.sessionStore.IsExpanded(msg.ref) {
			m.sessionStore.SetDiscovery(msg.ref, m.runtimeSessions(msg.ref))
		}

	case sessionDeletedMsg:
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to delete session: %v", msg.err)
		} else {
			m.message = fmt.Sprintf("Deleted session %s", msg.sessionName)
		}
		if last, ok := m.sessionStore.LastActive(msg.ref); ok {
			if last.sessionName == msg.sessionName || (msg.groupID != "" && last.groupID == msg.groupID) {
				m.sessionStore.ClearLastActive(msg.ref)
			}
		}
		fleetPage := m.fleetPage
		if msg.groupID != "" {
			key := computeGroupKey(msg.ref.Fleet, msg.ref.Instance, msg.groupID)
			delete(fleetPage.savedGroups, key)
			if m.st != nil && m.st.GroupLayouts != nil {
				delete(m.st.GroupLayouts, key)
				_ = deleteGroupLayoutRemote(msg.ref.Fleet, msg.ref.Instance, msg.groupID)
			}
		}
		// Tear down the split only when the deletion targets the very
		// group/session we're attached to — must match instance too,
		// since group IDs are not unique across instances.
		deletedActive := fleetPage.split.ref == msg.ref &&
			(fleetPage.split.session == msg.sessionName ||
				(msg.groupID != "" && fleetPage.split.activeGroup.GroupID == msg.groupID))
		if deletedActive {
			if fleetPage.split.paneID != "" {
				killAllSplitPanes()
				unbindHostSplitKeys()
			}
			fleetPage.clearSplit()
		}
		m.refreshSessionsFromRuntime(msg.ref)

	case pollCreatingTickMsg:
		if len(m.creating) > 0 {
			m.reload()
			for key := range m.creating {
				parts := strings.SplitN(key, "/", 2)
				if len(parts) != 2 {
					continue
				}
				fleetName, instName := parts[0], parts[1]
				if f, ok := m.st.Fleets[fleetName]; ok {
					if instance, err := f.GetInstance(instName); err == nil {
						switch instance.Status {
						case fleet.StatusRunning:
							delete(m.creating, key)
							warnPath := fleetpaths.WarnPath(fleetName, instName)
							if warnData, err := os.ReadFile(warnPath); err == nil {
								_ = os.Remove(warnPath)
								firstLine := strings.SplitN(strings.TrimSpace(string(warnData)), "\n", 2)[0]
								m.message = fmt.Sprintf("Instance %s is running — %s (press L for details)", key, firstLine)
							} else {
								m.message = fmt.Sprintf("Instance %s is running (container: %s)",
									key, fleet.ShortContainerID(instance.ContainerID))
							}
						case fleet.StatusFailed:
							delete(m.creating, key)
							fleetPage := m.fleetPage
							if instance.Backend == fleet.BackendCodespaces && strings.HasPrefix(instance.Error, codespaceerr.AuthScope) {
								fleetPage.mode = viewCodespacesAuth
								fleetPage.dlg.fleet = fleetName
								fleetPage.dlg.inst = instName
								m.message = ""
							} else if instance.Backend == fleet.BackendCodespaces && strings.HasPrefix(instance.Error, codespaceerr.Machine) {
								fleetPage.mode = viewCodespacesMachine
								fleetPage.dlg.fleet = fleetName
								fleetPage.dlg.inst = instName
								m.message = ""
							} else if instance.Backend == fleet.BackendCodespaces && strings.HasPrefix(instance.Error, codespaceerr.Limit) {
								fleetPage.mode = viewCodespacesLimit
								fleetPage.dlg.fleet = fleetName
								fleetPage.dlg.inst = instName
								m.message = ""
							} else if fleetPage.mode == viewNormal && fleetPage.openKubeRecovery(fleetName, instance) {
								m.message = ""
							} else {
								m.message = fmt.Sprintf("Failed to create %s: %s", key, instance.Error)
							}
						}
					}
				}
			}
			if len(m.creating) > 0 {
				extraCmds = append(extraCmds, pollCreatingCmd())
			}
		}

	case instanceSpawnedMsg:
		// The server pre-created the record; pull it into view (the TUI still
		// renders from m.st) and start polling it to running.
		m.reload()
		if m.fleetPage != nil {
			m.fleetPage.buildRows(&m)
		}
		extraCmds = append(extraCmds, pollCreatingCmd())

	case groupCycleMsg:
		fleetPage := m.fleetPage
		if msg.seq == fleetPage.split.debounceSeq && !fleetPage.split.pendingGroup.Empty() {
			cmd := fleetPage.commitGroupCycle(&m)
			extraCmds = append(extraCmds, cmd)
		}
	}

	// 5. Forward to current page
	pageCmd := m.currentPage.Update(&m, msg)

	// 6. Return
	allCmds := []tea.Cmd{spinCmd, pageCmd}
	allCmds = append(allCmds, extraCmds...)
	return m, tea.Batch(allCmds...)
}

// View renders the current page. On quit it cleans up split panes
// and port forwards.
func (m model) View() string {
	if m.quitting {
		// Clean up split panes via the fleet page. Snapshot the current
		// tmux layout BEFORE killing panes so pane-size changes made
		// since the last group switch are persisted and replayed on the
		// next fleet startup.
		//
		// Bubbletea can call View() more than once while tearing down
		// after tea.Quit. Clear splitPaneID after the first pass so a
		// subsequent call doesn't re-enter this block — without that,
		// the second saveCurrentGroupLayout reads the post-kill tmux
		// layout (1 pane, TUI only) and overwrites the correct save
		// with a truncated single-pane record.
		fleetPage := m.fleetPage
		if fleetPage.split.paneID != "" {
			fleetPage.saveCurrentGroupLayout(&m)
			killAllSplitPanes()
			fleetPage.split.paneID = ""
			fleetPage.split.restoringGroupID = ""
		}
		m.portForwards.Shutdown()
		if m.inHostTmux {
			unbindHostSessionCycleKeys()
			unbindHostSplitKeys()
			unbindHostCloseKeys()
			unbindRefocusTUIKey()
			restorePaneChrome()
		}
		return ""
	}
	// Append EraseScreenBelow (\x1b[0J) so that whenever bubbletea
	// rewrites the last line, it also scrubs any stale characters
	// sitting beneath the TUI. This is a no-op while the last line's
	// content is unchanged (bubbletea's line-diff skips the line, the
	// escape is not re-executed). On the 1-second repaint tick the
	// accompanying WindowSizeMsg invalidates the full line cache,
	// forcing the last line — and thus this escape — to be rewritten
	// inside the same atomic buffer flush as the rest of the redraw.
	// Release notes overlay takes over the whole screen, centered.
	if m.releaseNotesShowing() {
		return m.viewReleaseNotes() + "\x1b[0J"
	}
	// ssh host-key prompt overlay (an unknown key awaiting accept/reject).
	if m.hostKeyPromptShowing() {
		return m.viewHostKeyPrompt() + "\x1b[0J"
	}
	// Delegated-copy confirmation overlay (host-touching `fc`).
	if m.copyConfirmShowing() {
		return m.viewCopyConfirm() + "\x1b[0J"
	}
	return m.currentPage.View(&m) + "\x1b[0J"
}

// ===========================================
// Sorting Helper
// ===========================================

// sortedFleetNames returns fleet names in stable alphabetical order.
func sortedFleetNames(fleets map[string]*fleet.Fleet) []string {
	names := make([]string, 0, len(fleets))
	for name := range fleets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ===========================================
// Entry Point
// ===========================================

// Run starts the TUI.
func Run() error {
	// Install (or refresh) the Fleet Admiral skill into ~/.claude/skills so the
	// user's coding agent can orchestrate fleet. Best-effort and hash-gated:
	// it's a cheap no-op once installed. The error is deliberately ignored — a
	// skill-install hiccup must never block startup, and client code does not
	// write the server-owned event log.
	_ = admiralskill.EnsureInstalled()

	// Register the fleet MCP server in the user's Claude Code config
	// (~/.claude.json) so an agent can actually CALL the tools that skill
	// teaches. Backgrounded because on a cold start the endpoint files only
	// appear once the auto-spawned daemon binds its MCP listener; the helper
	// polls for them and gives up silently — same best-effort contract as the
	// skill install, an MCP-install hiccup must never block (or slow) startup.
	go admiralmcp.EnsureInstalledEventually(30 * time.Second)

	m := newModel()

	// Start clipboard buffer polling when running inside tmux.
	// A goroutine polls the latest tmux buffer's name and contents to copy to the
	// system clipboard (wl-copy / xclip / pbcopy). This is the
	// universal clipboard mechanism that works on ALL terminals,
	// including those without OSC 52 support.
	var clipCancel context.CancelFunc
	if m.inHostTmux {
		if clipSync := newClipboardSync(); clipSync != nil {
			ctx, cancel := context.WithCancel(context.Background())
			clipCancel = cancel
			go clipSync.Start(ctx)
		}
	}

	program := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())

	// Subscribe to the fleet server's Watch stream for the TUI's lifetime,
	// injecting events into the program. Started via watchCtl so an armada
	// switch can bounce the stream onto a new endpoint; cancelling watchCtx
	// stops the current stream and any bounced successor.
	watchCtx, watchCancel := context.WithCancel(context.Background())
	startWatchStream(watchCtx, program) // initial generation is 0, matching model.watchGen's zero value

	// Virtual microphone provider: armed here (it needs the program to report
	// into), started once the config says the feature is on. newModel already
	// loaded the config, so converge now rather than waiting for a reload.
	startMicControl(watchCtx, program)
	startOutputControl(watchCtx, program)
	syncAudioFromConfig(m.config)

	// SSH-agent provider: armed here; it starts once the armada registry (loaded
	// at boot) says forwarding is on for the remote this TUI is connected to.
	startAgentControl(watchCtx, program)

	finalModel, err := program.Run()
	watchCancel()

	if clipCancel != nil {
		clipCancel()
	}

	// (The control-socket listeners live on the server now; nothing host-side to
	// tear down. The TUI session-lifecycle log moved to the server's fleet.log.)

	// Release the mutation connection (the Watch connection is closed by its own
	// goroutine when watchCtx is cancelled above).
	closeMutationConn()

	// If the user just performed a successful auto-update, replace
	// the current process with the freshly installed binary. Doing
	// the exec here (in the old fleet's Go process, after the TUI
	// has fully torn down) means the new fleet takes over this
	// process ID — it is NOT a child of the old fleet. That way ^C
	// in the new fleet exits cleanly instead of dropping back into
	// the old fleet.
	if err == nil {
		if finalAppModel, ok := finalModel.(model); ok && finalAppModel.pendingExecPath != "" {
			if execErr := syscall.Exec(finalAppModel.pendingExecPath, finalAppModel.pendingExecArgs, os.Environ()); execErr != nil {
				return fmt.Errorf("failed to launch updated fleet %q: %w", finalAppModel.pendingExecPath, execErr)
			}
			// syscall.Exec does not return on success.
		}
	}
	return err
}
