package tui

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/configutil"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/output"
	tea "github.com/charmbracelet/bubbletea"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// armada.go is the TUI side of the Fleet Armada feature: the registry of
// remote fleetd connections (settings page section), per-remote connection
// status pings, and the live switch of the TUI's active connection between
// "local" and a registered remote (the border selector on the main page).
//
// Persistence always targets the LOCAL daemon (armada_client.go); the switch
// itself works by swapping the FLEET_GATEWAY/FLEET_TOKEN (gateway remote) or
// FLEET_SSH (ssh:// remote) env vars — every fleetclient.Dial re-reads them,
// and spawned `fleet shell` children inherit them — then bouncing each
// connection the TUI holds. A remote's URL scheme decides its transport: a
// gateway URL carries a token the user pasted; an ssh:// URL carries none (the
// local daemon discovers it over SSH) and is dialed through a tunnel the local
// daemon maintains (fleetclient.EnvSSH).

// ===========================================
// Connection status
// ===========================================

// armadaConnState is the lifecycle of one remote's status indicator.
type armadaConnState int

const (
	armadaStatusUnknown armadaConnState = iota
	armadaStatusPinging
	armadaStatusConnected
	armadaStatusError
)

// armadaStatus is the latest ping outcome for one registered remote, keyed by
// URL in m.armadaStatus.
type armadaStatus struct {
	state armadaConnState
	err   string // human-readable cause, set when state == armadaStatusError
}

// armadaPingInterval is the re-ping cadence while the settings page is open
// (the page shows live status indicators; nothing pings in the background
// otherwise).
const armadaPingInterval = 10 * time.Second

// ===========================================
// Messages
// ===========================================

// armadaLoadedMsg delivers the registry from the local daemon.
type armadaLoadedMsg struct {
	remotes []configutil.ArmadaRemote
	err     error
}

// armadaPingResultMsg delivers one remote's ping outcome.
type armadaPingResultMsg struct {
	url string
	err error
}

// armadaPingTickMsg re-pings all remotes while the settings page is open.
type armadaPingTickMsg struct{}

// armadaRecheckMsg delivers the registry re-read on armadaRecheckInterval, so
// a change made elsewhere (another TUI turning [ agent: on ] off) reaches this
// TUI's agent provider without the user opening Settings.
type armadaRecheckMsg struct {
	remotes []configutil.ArmadaRemote
	err     error
}

// armadaTestResultMsg delivers the registration connection test outcome for
// the add flow ("+ Remote Fleet"). On success the remote is saved.
type armadaTestResultMsg struct {
	url   string
	token string
	err   error
}

// armadaSaveResultMsg delivers the outcome of persisting the edited registry
// (add, delete, or an agent-forwarding toggle). remotes is the saved list
// (post server normalization).
type armadaSaveResultMsg struct {
	remotes []configutil.ArmadaRemote
	action  string // "added" / "removed" / armadaActionAgent, for the status message
	// removedIdx is the row the cursor goes back to: the index the delete
	// removed (or the toggled row), -1 for adds (the add button).
	removedIdx int
	err        error
}

// armadaActionAgent marks a save that toggled a remote's agent forwarding: the
// cursor stays on that row's toggle and the status line names the new state.
const armadaActionAgent = "agent"

// armadaSwitchedMsg delivers the post-switch state/config reload. gen is the
// connection generation the reload was started for, so a late reply from an
// abandoned switch can be discarded.
type armadaSwitchedMsg struct {
	label  string
	gen    int
	st     *configutil.State
	config *configutil.Config
	err    error
}

// armadaConfigLoadedMsg delivers a config refetch triggered when the new
// daemon's first Watch state arrives after a switch whose synchronous reload
// had failed (slow endpoint).
type armadaConfigLoadedMsg struct {
	gen    int
	config *configutil.Config
	err    error
}

// ===========================================
// Commands
// ===========================================

// fetchArmadaCmd loads the registry from the local daemon.
func fetchArmadaCmd() tea.Cmd {
	return func() tea.Msg {
		remotes, err := fetchArmadaLocal()
		return armadaLoadedMsg{remotes: remotes, err: err}
	}
}

// armadaRecheckInterval is how often the TUI re-reads the registry (the same
// cadence as a CLI command's provider). A var so tests can shorten it.
var armadaRecheckInterval = 30 * time.Second

// armadaRecheckCmd re-reads the registry after armadaRecheckInterval.
func armadaRecheckCmd() tea.Cmd {
	return tea.Tick(armadaRecheckInterval, func(time.Time) tea.Msg {
		remotes, err := fetchArmadaLocal()
		return armadaRecheckMsg{remotes: remotes, err: err}
	})
}

// pingArmadaCmd probes one remote.
func pingArmadaCmd(url, token string) tea.Cmd {
	return func() tea.Msg {
		return armadaPingResultMsg{url: url, err: pingArmadaRemote(url, token)}
	}
}

// armadaPingTickCmd schedules the next status sweep.
func armadaPingTickCmd() tea.Cmd {
	return tea.Tick(armadaPingInterval, func(time.Time) tea.Msg { return armadaPingTickMsg{} })
}

// testArmadaRemoteCmd runs the registration connection test.
func testArmadaRemoteCmd(url, token string) tea.Cmd {
	return func() tea.Msg {
		return armadaTestResultMsg{url: url, token: token, err: pingArmadaRemote(url, token)}
	}
}

// saveArmadaCmd persists the edited registry to the local daemon.
func saveArmadaCmd(remotes []configutil.ArmadaRemote, action string, removedIdx int) tea.Cmd {
	return func() tea.Msg {
		saved, err := saveArmadaLocal(remotes)
		if err != nil {
			return armadaSaveResultMsg{action: action, removedIdx: removedIdx, err: err}
		}
		return armadaSaveResultMsg{remotes: saved, action: action, removedIdx: removedIdx}
	}
}

// switchReloadCmd refetches state + config over the NEW endpoint after a
// switch. Runs in a tea.Cmd goroutine: dialing an unreachable remote takes
// seconds and must not stall the Update loop. gen tags the result so a reply
// from a superseded switch is dropped.
func switchReloadCmd(label string, gen int) tea.Cmd {
	return func() tea.Msg {
		st, err := fetchStateLegacy()
		if err != nil {
			return armadaSwitchedMsg{label: label, gen: gen, err: err}
		}
		config, err := fetchConfigLegacy()
		if err != nil {
			return armadaSwitchedMsg{label: label, gen: gen, err: err}
		}
		return armadaSwitchedMsg{label: label, gen: gen, st: st, config: config}
	}
}

// reloadConfigCmd refetches just the config over the current endpoint, gen
// tagged so a reply from a superseded connection is dropped.
func reloadConfigCmd(gen int) tea.Cmd {
	return func() tea.Msg {
		config, err := fetchConfigLegacy()
		return armadaConfigLoadedMsg{gen: gen, config: config, err: err}
	}
}

// ===========================================
// Central message handling (model.Update step 3)
// ===========================================

// handleArmadaMsg processes every armada message. Lives on the model (not the
// settings page) because the registry and statuses outlive page switches; the
// settings page's add/delete flow state is updated when that page is current.
func (m *model) handleArmadaMsg(msg tea.Msg) tea.Cmd {
	settingsPage, _ := m.currentPage.(*settingsPage)

	switch msg := msg.(type) {
	case armadaLoadedMsg:
		if msg.err != nil {
			// The local daemon should always be reachable (it auto-spawns); a
			// failure here is worth surfacing only where the registry is shown.
			if settingsPage != nil {
				m.message = fmt.Sprintf("Failed to load remote fleets: %v", msg.err)
			}
			return nil
		}
		m.armadaRemotes = msg.remotes
		m.syncAgentProvider()
		return m.pingAllArmadaCmd()

	case armadaRecheckMsg:
		// Quietly: an unreadable registry keeps the current state until the
		// next read, and an add/delete in flight owns the list until it lands.
		if msg.err == nil && (settingsPage == nil || !settingsPage.armadaBusy) {
			m.armadaRemotes = msg.remotes
			m.syncAgentProvider()
		}
		return armadaRecheckCmd()

	case armadaPingTickMsg:
		if settingsPage == nil {
			// Left the settings page — let the tick loop die.
			m.armadaTickArmed = false
			return nil
		}
		return tea.Batch(armadaPingTickCmd(), m.pingAllArmadaCmd())

	case armadaPingResultMsg:
		explicit := m.armadaExplicitPing[msg.url]
		delete(m.armadaExplicitPing, msg.url)
		st := armadaStatus{state: armadaStatusConnected}
		prompted := false
		if msg.err != nil {
			st = armadaStatus{state: armadaStatusError, err: armadaPingErrText(msg.url, msg.err)}
			if uk := fleetclient.UnknownSSHHostKey(msg.err); uk != nil && len(uk.GetKeys()) > 0 {
				st.err = "unknown host key — press enter to review"
				// Only a ping the user asked for (enter on the row, or on the
				// current entry in the Armada selector) prompts; the background
				// status sweep just shows the state.
				if explicit {
					prompted = m.offerHostKey(msg.url, msg.err, hostKeyOriginPing)
				}
			}
		}
		m.armadaStatus[msg.url] = st
		if explicit && !prompted {
			// The user asked for this ping (enter on a Settings row, or on the
			// current entry in the Armada selector) and no prompt took it
			// over: show the outcome on the status line. A success is worded as
			// a probe result unless this is the connection the TUI is on.
			name := m.armadaNameFor(msg.url)
			switch {
			case msg.err != nil:
				m.message = name + ": " + st.err
			case msg.url == armadaCurrentKey():
				m.message = "Connected to " + name
			default:
				m.message = name + " is reachable"
			}
		}
		return nil

	case armadaTestResultMsg:
		if settingsPage == nil || settingsPage.armadaAddStage != armadaAddTesting {
			return nil // flow cancelled or page left; drop the stale result
		}
		if msg.err != nil {
			if m.offerHostKey(msg.url, msg.err, hostKeyOriginAdd) {
				// The flow stays in its testing stage under the prompt; accept
				// finishes the registration, reject cancels it.
				return nil
			}
			settingsPage.cancelArmadaAdd()
			m.message = fmt.Sprintf("Connection test failed: %s", armadaPingErrText(msg.url, msg.err))
			return nil
		}
		m.armadaStatus[msg.url] = armadaStatus{state: armadaStatusConnected}
		next := append(slices.Clone(m.armadaRemotes), configutil.ArmadaRemote{URL: msg.url, Token: msg.token})
		return saveArmadaCmd(next, "added", -1)

	case armadaSaveResultMsg:
		if settingsPage != nil {
			settingsPage.cancelArmadaAdd()
			settingsPage.armadaBusy = false
			settingsPage.armadaDeleteFocused = false
			settingsPage.armadaDeleteConfirm = false
			if msg.action != armadaActionAgent {
				settingsPage.armadaAgentFocused = false
			}
		}
		if msg.err != nil {
			m.message = fmt.Sprintf("Failed to save remote fleets: %v", msg.err)
			return nil
		}
		m.armadaRemotes = msg.remotes
		m.syncAgentProvider()
		if msg.action == armadaActionAgent {
			// The list did not change shape: the cursor stays on the toggle.
			m.message = m.agentToggleSavedMessage(msg.removedIdx)
			return nil
		}
		if settingsPage != nil {
			// The list length changed under the cursor; re-pin it sensibly.
			if msg.removedIdx >= 0 && len(msg.remotes) > 0 {
				settingsPage.cursorToItem(m, settingsItemArmadaBase+min(msg.removedIdx, len(msg.remotes)-1))
			} else {
				settingsPage.cursorToItem(m, settingsItemArmadaAdd)
			}
		}
		m.message = "Remote fleet " + msg.action
		if msg.action == "added" && len(msg.remotes) > 0 && msg.remotes[len(msg.remotes)-1].ForwardAgent {
			// The daemon turned it on because the user's ssh config forwards
			// an agent to that host: say so, it is never a silent default.
			m.message += " — [ agent: on ] from your ssh config (ForwardAgent yes)"
		}
		return nil

	case armadaSwitchedMsg:
		// A switch made after this reload was dispatched bumped the generation;
		// a late reply from the abandoned switch must not clobber the current
		// connection's state.
		if msg.gen != m.watchGen {
			return nil
		}
		if msg.err != nil {
			// An unknown ssh host key is the user's call: prompt instead of
			// waiting for a connection that can never come.
			if url := currentSSHURL(); url != "" && m.offerHostKey(url, msg.err, hostKeyOriginConnect) {
				return nil
			}
			// The new endpoint isn't answering yet (slow remote, or a local
			// auto-spawn still coming up). Don't set the sticky m.err banner —
			// the bounced Watch stream keeps retrying and pushes IncludeInitial
			// state when it lands, and the user can switch back at any time.
			m.message = fmt.Sprintf("Switched to %s — waiting for it to come online…", msg.label)
			return nil
		}
		m.st = msg.st
		m.config = msg.config
		syncAudioFromConfig(msg.config)
		m.armadaConfigPending = false
		m.err = nil
		m.resumeCreatingFromState()
		m.reconcileSavedGroups()
		m.pruneOrphanedSavedGroups()
		if m.fleetPage != nil {
			m.fleetPage.buildRows(m)
		}
		m.message = fmt.Sprintf("Switched to %s", msg.label)
		return m.postSwitchFetchCmd()

	case armadaConfigLoadedMsg:
		// Late config refetch after a slow switch (see armadaConfigPending).
		if msg.gen != m.watchGen || msg.err != nil || msg.config == nil {
			return nil
		}
		m.config = msg.config
		syncAudioFromConfig(msg.config)
		return m.postSwitchFetchCmd()
	}
	return nil
}

// resumeCreatingFromState repopulates m.creating from the freshly fetched
// state, mirroring newModel's startup logic so the new daemon's in-progress
// instances are tracked to completion.
func (m *model) resumeCreatingFromState() {
	if m.st == nil {
		return
	}
	for fleetName, f := range m.st.Fleets {
		for _, instance := range f.Instances {
			if instance.Status == fleet.StatusCreating || instance.Status == fleet.StatusCloning {
				m.creating[fleetName+"/"+instance.Name] = true
			}
		}
	}
}

// postSwitchFetchCmd re-runs the daemon-derived auto-fetches a fresh boot would
// (codespace machine types) plus the creating-poll, so the new daemon's config
// drives the settings page instead of the old one's stale lists.
func (m *model) postSwitchFetchCmd() tea.Cmd {
	var cmds []tea.Cmd
	if len(m.creating) > 0 {
		cmds = append(cmds, pollCreatingCmd())
	}
	if repo := m.firstFleetRepo(); repo != "" {
		m.codespaceFetchingMachines = true
		cmds = append(cmds, fetchCodespaceMachinesCmd(repo))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// pingAllArmadaCmd marks every pingable remote (registered remotes plus an
// unregistered gateway/ssh boot remote) as pinging and probes them
// concurrently. Remotes already mid-ping are skipped so overlapping sweeps
// (tick + manual) don't double-probe. Pinging an ssh:// remote makes the local
// daemon bring its tunnel up, so a later switch to it is instant.
func (m *model) pingAllArmadaCmd() tea.Cmd {
	type target struct{ url, token string }
	var targets []target
	for _, r := range m.armadaRemotes {
		targets = append(targets, target{r.URL, r.Token})
	}
	// A boot remote shows in the dropdown as "(env)" even when not registered,
	// so give it a status too.
	for _, boot := range []target{{m.bootGateway, m.bootToken}, {m.bootSSH, ""}} {
		if boot.url == "" || m.armadaRegistered(boot.url) {
			continue
		}
		targets = append(targets, boot)
	}

	var cmds []tea.Cmd
	for _, t := range targets {
		if m.armadaStatus[t.url].state == armadaStatusPinging {
			continue
		}
		m.armadaStatus[t.url] = armadaStatus{state: armadaStatusPinging}
		cmds = append(cmds, pingArmadaCmd(t.url, t.token))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// armadaRegistered reports whether url is in the registry.
func (m *model) armadaRegistered(url string) bool {
	for _, r := range m.armadaRemotes {
		if r.URL == url {
			return true
		}
	}
	return false
}

// armadaPingErrText folds a ping error into a short human cause. The gRPC code
// distinguishes where the chain broke (see fleetclient.Ping); the URL's
// transport words it (a gateway hop vs the local daemon's ssh tunnel).
func armadaPingErrText(url string, err error) string {
	ssh := fleetclient.IsSSHURL(url)
	switch status.Code(err) {
	case codes.Unauthenticated:
		if ssh {
			return "remote refused the discovered token"
		}
		return "invalid token"
	case codes.NotFound:
		return "unknown session — daemon offline or Remote Fleet disabled"
	case codes.Unavailable:
		if ssh {
			return "ssh tunnel unreachable"
		}
		return "gateway unreachable"
	case codes.DeadlineExceeded:
		return "timed out"
	case codes.FailedPrecondition:
		// The local daemon could not bring the ssh tunnel up; its message is
		// already user-facing (ssh's own diagnostic, or "SSH mode is off").
		return status.Convert(err).Message()
	default:
		return err.Error()
	}
}

// ===========================================
// Armada selector entries + live switch
// ===========================================

// armadaEntry is one row of the main-page Armada dropdown. Exactly one of url
// (a gateway or ssh:// remote) / server (a plain FLEET_SERVER target) is set
// for a remote; both empty means local. displayName is the short, user-facing
// name (hostname, disambiguated when two entries share a host).
type armadaEntry struct {
	displayName string
	url         string // gateway or ssh:// URL ("" unless a URL entry)
	token       string
	server      string // FLEET_SERVER host:port ("" unless a plain-TCP entry)
	env         bool   // an unregistered boot endpoint (shown with "(env)")
	current     bool
}

// Transport badges: every remote entry wears one so the connection mode is
// always visible (the dropdown, the border selector, the settings rows).
const (
	armadaBadgeGateway = "[gtwy]"
	armadaBadgeSSH     = "[ssh]"
	armadaBadgeTCP     = "[tcp]"
)

// badge is the entry's transport badge ("" for local).
func (e armadaEntry) badge() string {
	return armadaURLBadge(e.url, e.server)
}

// armadaURLBadge picks the transport badge for a remote: ssh:// → [ssh], any
// other URL → [gtwy], a plain FLEET_SERVER target → [tcp], nothing → "".
func armadaURLBadge(url, server string) string {
	switch {
	case url != "" && fleetclient.IsSSHURL(url):
		return armadaBadgeSSH
	case url != "":
		return armadaBadgeGateway
	case server != "":
		return armadaBadgeTCP
	default:
		return ""
	}
}

// key uniquely identifies the endpoint an entry points at, matching
// armadaCurrentKey()'s encoding so "is this the active connection?" is a
// string compare.
func (e armadaEntry) key() string {
	switch {
	case e.url != "":
		return e.url
	case e.server != "":
		return "server:" + e.server
	default:
		return ""
	}
}

// host returns the hostname an entry points at ("" for local). A gateway URL
// yields its host; a FLEET_SERVER target yields its host (port dropped).
// Hostnames are case-insensitive, so the result is lower-cased — both for the
// display and so collision counting treats differently-cased hosts as one.
func (e armadaEntry) host() string {
	if e.url != "" {
		if u, err := url.Parse(e.url); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
		return e.url
	}
	if e.server != "" {
		if h, _, err := net.SplitHostPort(e.server); err == nil && h != "" {
			return strings.ToLower(h)
		}
		return strings.ToLower(e.server)
	}
	return ""
}

// sessionID8 returns the first 8 characters of a gateway URL's session id (the
// last path segment), used to disambiguate two gateways on the same host. An
// ssh:// URL has no session id (it is disambiguated by its user/port instead —
// see armadaDisplayName).
func (e armadaEntry) sessionID8() string {
	if e.url == "" || fleetclient.IsSSHURL(e.url) {
		return ""
	}
	u, err := url.Parse(e.url)
	if err != nil {
		return ""
	}
	seg := strings.Trim(u.Path, "/")
	if i := strings.LastIndex(seg, "/"); i >= 0 {
		seg = seg[i+1:]
	}
	if len(seg) > 8 {
		seg = seg[:8]
	}
	return seg
}

// armadaEntries builds the dropdown: local first, then every registered
// remote, then — when the TUI was booted pointing at an UNREGISTERED remote
// (FLEET_GATEWAY, FLEET_SSH or FLEET_SERVER) — that boot remote, so the current
// selection is always present and selectable. Each entry's displayName is its
// hostname, disambiguated when another entry shares the same host.
func (m *model) armadaEntries() []armadaEntry {
	current := armadaCurrentKey()
	entries := []armadaEntry{{}} // local
	for _, r := range m.armadaRemotes {
		entries = append(entries, armadaEntry{url: r.URL, token: r.Token})
	}
	if m.bootGateway != "" && !m.armadaRegistered(m.bootGateway) {
		entries = append(entries, armadaEntry{url: m.bootGateway, token: m.bootToken, env: true})
	}
	if m.bootSSH != "" && !m.armadaRegistered(m.bootSSH) {
		entries = append(entries, armadaEntry{url: m.bootSSH, env: true})
	}
	if m.bootServer != "" {
		// FLEET_SERVER targets aren't registrable (no token / gateway), so the
		// boot value is the only way to represent or return to one.
		entries = append(entries, armadaEntry{server: m.bootServer, env: true})
	}

	// Count hosts so entries sharing one can be disambiguated by session id.
	hostCounts := map[string]int{}
	for _, e := range entries {
		if h := e.host(); h != "" {
			hostCounts[h]++
		}
	}
	for i := range entries {
		entries[i].current = entries[i].key() == current
		entries[i].displayName = armadaDisplayName(entries[i], hostCounts)
	}
	return entries
}

// armadaDisplayName renders the short name for an entry: "local" for the local
// daemon, otherwise the hostname — disambiguated when another entry shares the
// host (a gateway by " - <sid8>", an ssh remote by its user@host[:port]
// authority), and suffixed with " (env)" for an unregistered boot endpoint.
func armadaDisplayName(e armadaEntry, hostCounts map[string]int) string {
	h := e.host()
	if h == "" {
		return "local"
	}
	name := h
	if hostCounts[h] > 1 {
		if sid := e.sessionID8(); sid != "" {
			name = h + " - " + sid
		} else if auth := e.sshAuthority(); auth != "" {
			name = auth
		}
	}
	if e.env {
		name += " (env)"
	}
	return name
}

// sshAuthority returns an ssh:// entry's [user@]host[:port] (lower-cased host),
// or "" for any other entry.
func (e armadaEntry) sshAuthority() string {
	if e.url == "" || !fleetclient.IsSSHURL(e.url) {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(e.url))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	auth := strings.ToLower(u.Host)
	if u.User != nil && u.User.Username() != "" {
		auth = u.User.Username() + "@" + auth
	}
	return auth
}

// armadaNameFor is the dropdown display name for url (disambiguated like the
// selector shows it), falling back to the bare host for an unlisted URL.
func (m *model) armadaNameFor(url string) string {
	for _, e := range m.armadaEntries() {
		if e.url == url {
			return e.displayName
		}
	}
	return (armadaEntry{url: url}).host()
}

// armadaCurrentBadge is the active connection's transport badge for the border
// selector ("" for local). Same precedence as armadaCurrentKey (gateway, then
// ssh, then plain server), so the badge and the key can never disagree.
func (m *model) armadaCurrentBadge() string {
	if gw := os.Getenv(fleetclient.EnvGateway); gw != "" {
		return armadaURLBadge(gw, "")
	}
	if ssh := os.Getenv(fleetclient.EnvSSH); ssh != "" {
		return armadaURLBadge(ssh, "")
	}
	return armadaURLBadge("", os.Getenv(fleetclient.EnvServer))
}

// armadaCurrentDisplay is the active connection's short name for the border
// selector (matching its dropdown entry).
func (m *model) armadaCurrentDisplay() string {
	for _, e := range m.armadaEntries() {
		if e.current {
			return e.displayName
		}
	}
	// The live connection isn't in the registry (e.g. its entry was just
	// deleted while connected) — show its hostname straight from the env rather
	// than wrongly claiming "local".
	if gw := os.Getenv(fleetclient.EnvGateway); gw != "" {
		return (armadaEntry{url: gw}).host()
	}
	if ssh := os.Getenv(fleetclient.EnvSSH); ssh != "" {
		return (armadaEntry{url: ssh}).host()
	}
	if srv := os.Getenv(fleetclient.EnvServer); srv != "" {
		return (armadaEntry{server: srv}).host()
	}
	return "local"
}

// armadaCurrentKey identifies the active connection from the live env (the env
// IS the switch mechanism, so it's correct whether the connection came from
// boot or a runtime switch). "" = local. Gateway and ssh remotes are both keyed
// by their URL (the schemes never collide).
func armadaCurrentKey() string {
	if gw := os.Getenv(fleetclient.EnvGateway); gw != "" {
		return gw
	}
	if ssh := os.Getenv(fleetclient.EnvSSH); ssh != "" {
		return ssh
	}
	if srv := os.Getenv(fleetclient.EnvServer); srv != "" {
		return "server:" + srv
	}
	return ""
}

// switchArmada retargets the TUI onto entry's daemon: tear down everything
// bound to the old connection, swap the env vars every dial path re-reads,
// bounce the Watch stream, blank the daemon-derived caches, and kick off the
// async state/config reload. The Watch reconnect (IncludeInitialState) and
// the reload both repopulate the view.
func (m *model) switchArmada(entry armadaEntry) tea.Cmd {
	fleetPage := m.fleetPage
	for _, start := range m.desktopStarts {
		start.cancel()
	}
	m.desktopStarts = nil

	// 1. The env vars are the single switch point: every fleetclient.Dial
	// re-reads them, IsRemote() follows, and `fleet shell` children spawned
	// from here on inherit them. Swap them FIRST so any RPC that re-dials
	// during the teardown below targets the NEW endpoint, never the old one.
	switch {
	case entry.url != "" && fleetclient.IsSSHURL(entry.url):
		// The local daemon resolves the tunnel address + token per dial; no
		// token env (the remote's token never leaves the daemons). An explicit
		// switch is the user acting on this remote again, so a host key they
		// rejected earlier may be asked about afresh instead of staying silent.
		m.forgetHostKeyRejections(entry.url)
		_ = os.Setenv(fleetclient.EnvSSH, entry.url)
		_ = os.Unsetenv(fleetclient.EnvGateway)
		_ = os.Unsetenv(fleetclient.EnvToken)
		_ = os.Unsetenv(fleetclient.EnvServer)
	case entry.url != "":
		_ = os.Setenv(fleetclient.EnvGateway, entry.url)
		_ = os.Setenv(fleetclient.EnvToken, entry.token)
		_ = os.Unsetenv(fleetclient.EnvSSH)
		_ = os.Unsetenv(fleetclient.EnvServer)
	case entry.server != "":
		_ = os.Setenv(fleetclient.EnvServer, entry.server)
		_ = os.Unsetenv(fleetclient.EnvGateway)
		_ = os.Unsetenv(fleetclient.EnvSSH)
		_ = os.Unsetenv(fleetclient.EnvToken)
	default: // local
		_ = os.Unsetenv(fleetclient.EnvGateway)
		_ = os.Unsetenv(fleetclient.EnvSSH)
		_ = os.Unsetenv(fleetclient.EnvServer)
		_ = os.Unsetenv(fleetclient.EnvToken)
	}
	// The SSH agent follows the connection too: stop providing to the daemon
	// being left, and start providing to the new one if forwarding is on for it.
	m.syncAgentProvider()

	// Mirror the swap into the tmux server environment so split-pane / bound-key
	// `fleet shell` children — which tmux spawns from ITS environment, not this
	// process's live os.Environ() — connect to the new daemon too. Without this
	// a switched session opens a shell against the OLD/local daemon and fails to
	// resolve the new fleet ("fleet not found").
	syncTmuxArmadaEnv(m)

	// 2. Split panes run child processes attached to the old daemon. Bump the
	// restore sequence so an in-flight group restore's splitPaneMsg is rejected
	// (it would otherwise bind a pane to the old fleet and persist its layout).
	if fleetPage != nil {
		fleetPage.split.restoreSeq++
		if fleetPage.split.paneID != "" {
			killAllSplitPanes()
			unbindHostSplitKeys()
			fleetPage.clearSplit()
		}
	}

	// 3. Port-forward listeners (and browser proxies riding them) hold dialer
	// closures over the old connection.
	m.portForwards.Shutdown()
	m.activeBrowser = make(map[string]string)

	// 4. Drop the cached mutation conn; the next RPC re-dials with the new env
	// (set in step 1). dialMutation no longer holds its lock across Dial, so
	// this can't freeze the Update loop behind a slow in-flight dial.
	closeMutationConn()

	// 5. Reconnect the Watch stream to the new endpoint and adopt the new
	// connection generation, so events still in flight from the OLD stream are
	// dropped instead of repainting the just-switched caches.
	m.watchGen = bounceWatchStream()

	// 6. Blank every daemon-derived cache so nothing from the old fleet lingers
	// (m.runtime merges by key and would otherwise keep stale rows; m.config
	// must not leak the old daemon's settings into the new daemon's settings
	// page / saves). The reload (or the Watch initial state) repopulates them.
	m.st = &configutil.State{}
	m.pstate = nil
	m.config = placeholderConfig()
	m.armadaConfigPending = true
	// The microphone follows the connection: stop providing to the daemon being
	// left now. The new daemon's config (armadaSwitchedMsg) decides whether to
	// start again — never assume the feature is on over there.
	// (m.micStatus is left for the stopping provider's parting status to clear:
	// until the recorder is really gone the badge must not say otherwise.)
	syncAudioFromConfig(m.config)
	clear(m.runtime)
	clear(m.creating)
	m.jobSteps = nil
	m.remoteMcpStatus = nil
	m.micSources = nil // the other daemon has its own set of microphone clients
	m.outputTargets = nil
	m.outputStatus = output.Status{}
	m.outputRevision = 0
	// The fleetd rows of Tool Status describe the daemon being left.
	m.daemonTools = nil
	// So do its Kubernetes connections, and the tests and logins still
	// streaming from it.
	m.resetKube()
	// And its automation status, and a Log in waiting on one of its instances.
	m.automationStatus = nil
	if m.fleetPage != nil {
		m.fleetPage.pendingLogin = nil
	}
	if page, ok := m.currentPage.(*settingsPage); ok {
		page.kubeDialog = nil
		page.resetKubeRowFocus()
	}
	m.codespaceMachines = nil
	m.codespaceFetchingMachines = false
	m.sessionStore = NewSessionStore()
	m.err = nil
	if fleetPage != nil {
		fleetPage.savedGroups = make(map[string]savedGroup)
		fleetPage.collapsed = make(map[string]bool)
		fleetPage.cursor = 0
		fleetPage.armadaSel.focused = false
		fleetPage.buildRows(m)
	}

	m.message = fmt.Sprintf("Switching to %s…", entry.displayName)
	return switchReloadCmd(entry.displayName, m.watchGen)
}

// syncTmuxArmadaEnv mirrors the FLEET_GATEWAY/FLEET_TOKEN/FLEET_SSH/FLEET_SERVER
// env onto the tmux server's global environment so panes tmux spawns AFTER a
// switch (split-window, the bound %/" keys) inherit the new connection. tmux
// captures its environment at session start, so an in-process os.Setenv alone
// never reaches these children. The TUI's agent hint (tuiAgentHint) goes with
// it — set while remote, unset when local — so those `fleet shell` children
// start at once like the ones attachExecCmd spawns. A hint left behind after
// the TUI exits only spares a later shell the attach wait and the notice.
// No-op when not running inside tmux.
func syncTmuxArmadaEnv(m *model) {
	if !m.inHostTmux {
		return
	}
	for _, name := range []string{fleetclient.EnvGateway, fleetclient.EnvToken, fleetclient.EnvSSH, fleetclient.EnvServer} {
		setTmuxGlobalEnv(name, os.Getenv(name))
	}
	setTmuxGlobalEnv(fleetclient.EnvTUIProvidesAgent, tuiAgentHint())
}

// setTmuxGlobalEnv sets name in the tmux server's global environment, or
// unsets it for an empty value. A var so tests can observe the mirror without
// a tmux server.
var setTmuxGlobalEnv = func(name, value string) {
	if value != "" {
		_ = exec.Command("tmux", "set-environment", "-g", name, value).Run()
	} else {
		_ = exec.Command("tmux", "set-environment", "-gu", name).Run()
	}
}

// updateArmadaSelect handles the Armada dropdown (opened from the selector on
// the list box's top border): j/k move, enter switches the TUI's active fleetd
// connection to the chosen entry, esc cancels. Selecting the current entry is
// a no-op — registration and selection are deliberately separate.
func (fleetPage *fleetPage) updateArmadaSelect(m *model, msg tea.Msg) tea.Cmd {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	entries := m.armadaEntries()
	n := len(entries)
	switch keyMsg.String() {
	case "esc", "q", "ctrl+c":
		fleetPage.mode = viewNormal
		return nil
	case "up", "k":
		fleetPage.armadaSel.dialogRow = (fleetPage.armadaSel.dialogRow - 1 + n) % n
		return nil
	case "down", "j", "tab":
		fleetPage.armadaSel.dialogRow = (fleetPage.armadaSel.dialogRow + 1) % n
		return nil
	case "enter", " ":
		fleetPage.mode = viewNormal
		entry := entries[min(fleetPage.armadaSel.dialogRow, n-1)]
		if entry.current {
			// Retry the current remote only when it is KNOWN bad: its row shows
			// an error (and invites this keypress), or the dropdown's own
			// re-ping is still in flight but a host key the user rejected is on
			// record. A healthy connection that merely hasn't answered the
			// re-ping yet stays "Already connected".
			st := m.armadaStatus[entry.url].state
			if entry.url != "" && (st == armadaStatusError || (st == armadaStatusPinging && m.hasHostKeyRejection(entry.url))) {
				m.forgetHostKeyRejections(entry.url)
				m.armadaExplicitPing[entry.url] = true
				m.armadaStatus[entry.url] = armadaStatus{state: armadaStatusPinging}
				m.message = "Retrying " + entry.displayName + "…"
				return pingArmadaCmd(entry.url, entry.token)
			}
			m.message = "Already connected to " + entry.displayName
			return nil
		}
		return m.switchArmada(entry)
	}
	return nil
}

// armadaSelectState is the Armada selector embedded in the list box's TOP
// BORDER line ("╭─ Armada [ local ] ──╮"). It is part of the j/k navigation
// cycle as a virtual stop ABOVE the first row: focused is true while the
// cursor is on it (up from the top row focuses it; up again wraps to the
// bottom). Enter/Space (or `A`, or a mouse click) opens the dropdown.
// dialogRow is the dropdown cursor while mode == viewArmadaSelect. y + x0/x1
// record the label's on-screen position and column span during View() for
// mouse hit-testing (-1 = not rendered).
type armadaSelectState struct {
	focused   bool
	dialogRow int
	y         int
	x0        int
	x1        int
}

func (fleetPage *fleetPage) renderArmadaSelectDialog(m *model) string {
	var b strings.Builder
	b.WriteString("\n")
	entries := m.armadaEntries()
	var opts strings.Builder
	for i, e := range entries {
		suffix := ""
		if badge := e.badge(); badge != "" {
			suffix = "  " + dimStyle.Render(badge)
		}
		if e.url != "" {
			suffix += "  " + armadaStatusValue(m, e.url)
		}
		if e.current {
			suffix += "  " + dimStyle.Render("(current)")
		}
		if fleetPage.armadaSel.dialogRow == i {
			opts.WriteString(cursorStyle.Render("> ") + selectedStyle.Render(e.displayName) + suffix)
		} else {
			opts.WriteString("  " + dialogLabel.Render(e.displayName) + suffix)
		}
		opts.WriteString("\n")
	}
	dialog := fmt.Sprintf(
		"%s\n\n%s\n\n%s",
		dialogTitle.Render("Switch armada"),
		strings.TrimRight(opts.String(), "\n"),
		dialogHint.Render("[j/k] Select  [enter/space] Switch  [q/esc] Cancel"),
	)
	b.WriteString(dialogBox.Render(dialog))
	b.WriteString("\n")

	return b.String()
}

// openArmadaSelect opens the armada dropdown with the cursor on the current
// connection, refreshing the remotes' status indicators.
func (fleetPage *fleetPage) openArmadaSelect(m *model) tea.Cmd {
	fleetPage.mode = viewArmadaSelect
	fleetPage.armadaSel.dialogRow = 0
	for i, e := range m.armadaEntries() {
		if e.current {
			fleetPage.armadaSel.dialogRow = i
			break
		}
	}
	return m.pingAllArmadaCmd()
}
