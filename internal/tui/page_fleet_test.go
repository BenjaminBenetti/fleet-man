package tui

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestUpdateNormalStopShortcutStopsRunningInstance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		fleetPage: fp,
	}

	calledFleet := ""
	calledInstance := ""
	restore := stubToggleInstance(func(fleetName, instanceName string) {
		calledFleet = fleetName
		calledInstance = instanceName
	})
	defer restore()

	cmd := fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})

	if inst.Status != fleet.StatusStopping {
		t.Fatalf("status = %q, want %q", inst.Status, fleet.StatusStopping)
	}

	msg := cmd().(operationDoneMsg)
	if calledFleet != "alpha" || calledInstance != "agent-1" {
		t.Fatalf("toggle called with %s/%s, want alpha/agent-1", calledFleet, calledInstance)
	}
	if msg.message != "Stopped alpha/agent-1" {
		t.Fatalf("message = %q, want %q", msg.message, "Stopped alpha/agent-1")
	}
}

func TestUpdateNormalStopShortcutStartsStoppedInstance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusStopped}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		fleetPage: fp,
	}

	restore := stubToggleInstance(func(fleetName, instanceName string) {})
	defer restore()

	cmd := fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})

	if inst.Status != fleet.StatusStarting {
		t.Fatalf("status = %q, want %q", inst.Status, fleet.StatusStarting)
	}

	msg := cmd().(operationDoneMsg)
	if msg.message != "Started alpha/agent-1" {
		t.Fatalf("message = %q, want %q", msg.message, "Started alpha/agent-1")
	}
}

func TestUpdateNormalStopShortcutRequiresInstanceRow(t *testing.T) {
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{fleetPage: fp}

	called := false
	restore := stubToggleInstance(func(fleetName, instanceName string) {
		called = true
	})
	defer restore()

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})

	if called {
		t.Fatal("toggle should not be called for a fleet header row")
	}
	if m.message != "Select an instance" {
		t.Fatalf("message = %q, want %q", m.message, "Select an instance")
	}
}

func TestUpdateNormalStopShortcutSkipsCreatingInstance(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusCreating}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{fleetPage: fp}

	called := false
	restore := stubToggleInstance(func(fleetName, instanceName string) {
		called = true
	})
	defer restore()

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})

	if called {
		t.Fatal("toggle should not be called for a creating instance")
	}
	if m.message != "Instance alpha/agent-1 is creating" {
		t.Fatalf("message = %q, want %q", m.message, "Instance alpha/agent-1 is creating")
	}
}

// TestViewFleetListShowsBranchItemForInstance checks the row's branch comes
// from the server: the live read pushed as InstanceRuntime.current_branch wins;
// without one (a stopped instance whose workspace can't be read, or no push
// yet) the row shows the last branch the server saw, then the requested one.
// The TUI never reads a checkout itself.
func TestViewFleetListShowsBranchItemForInstance(t *testing.T) {
	str := func(s string) *string { return &s }
	tests := []struct {
		name       string
		rt         *fleetgrpc.InstanceRuntime
		lastBranch string
		branch     string
		want       string
		wantAbsent []string
	}{
		{name: "live read", rt: &fleetgrpc.InstanceRuntime{CurrentBranch: str("feature/status-line")},
			lastBranch: "old", branch: "requested", want: "feature/status-line", wantAbsent: []string{"old", "requested"}},
		{name: "no live read shows the last branch seen", rt: &fleetgrpc.InstanceRuntime{},
			lastBranch: "feature/last-seen", branch: "requested", want: "feature/last-seen", wantAbsent: []string{"requested"}},
		{name: "no runtime yet, never seen: the requested branch", branch: "feature/requested", want: "feature/requested"},
		{name: "a detached live read stays blank", rt: &fleetgrpc.InstanceRuntime{CurrentBranch: str("")},
			lastBranch: "feature/last-seen", wantAbsent: []string{"feature/last-seen"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst := &fleet.Instance{
				Name:         "agent-1",
				Status:       fleet.StatusStopped,
				WorkspaceDir: "/workspace/alpha/agent-1",
				LastBranch:   tt.lastBranch,
				Branch:       tt.branch,
			}
			fp := newFleetPage()
			fp.rows = []row{
				{kind: rowFleetHeader, fleetName: "alpha"},
				{kind: rowInstance, fleetName: "alpha", instance: inst},
				{kind: rowSettings},
			}
			m := &model{
				st: &state.State{
					Fleets: map[string]*fleet.Fleet{
						"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
					},
				},
				sessionStore: NewSessionStore(),
				fleetPage:    fp,
				runtime:      map[string]*fleetgrpc.InstanceRuntime{},
			}
			if tt.rt != nil {
				m.runtime[rtKey("alpha", "agent-1")] = tt.rt
			}

			view := fp.viewFleetList(m)
			if tt.want != "" && !strings.Contains(view, tt.want+" ⬡") {
				t.Fatalf("view missing branch item %q:\n%s", tt.want, view)
			}
			for _, absent := range tt.wantAbsent {
				if strings.Contains(view, absent) {
					t.Fatalf("view unexpectedly shows %q:\n%s", absent, view)
				}
			}
		})
	}
}

func TestBuildRowsShowsSavedGroupWithoutLiveSessions(t *testing.T) {
	inst := &fleet.Instance{Name: "alpha", Status: fleet.StatusRunning, ContainerID: "abc"}
	fp := newFleetPage()
	key := computeGroupKey("repo", "alpha", "abc123")
	fp.savedGroups[key] = savedGroup{
		GroupID:      "abc123",
		FleetName:    "repo",
		InstanceName: "alpha",
		Sessions:     []string{"alpha~abc123", "alpha~abc123~ff00"},
		PaneCount:    2,
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"repo": {Name: "repo", Instances: []*fleet.Instance{inst}},
			},
		},
		sessionStore: func() *SessionStore {
			s := NewSessionStore()
			ref := InstanceRef{Fleet: "repo", Instance: "alpha"}
			s.SetExpanded(ref, true)
			s.SetDiscovery(ref, nil)
			return s
		}(),
		fleetPage: fp,
	}

	fp.buildRows(m)

	found := false
	for _, r := range fp.rows {
		if r.kind == rowSession && r.groupID == "abc123" {
			found = true
			if r.sessionName != "alpha~abc123" {
				t.Fatalf("sessionName = %q, want alpha~abc123", r.sessionName)
			}
			if r.groupSize != 2 {
				t.Fatalf("groupSize = %d, want 2", r.groupSize)
			}
		}
	}
	if !found {
		t.Fatalf("saved group row not found in %#v", fp.rows)
	}
}

func TestBuildRowsTabCount(t *testing.T) {
	inst := &fleet.Instance{Name: "alpha", Status: fleet.StatusRunning, ContainerID: "abc"}
	fp := newFleetPage()
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"repo": {Name: "repo", Instances: []*fleet.Instance{inst}},
			},
		},
		sessionStore: func() *SessionStore {
			s := NewSessionStore()
			ref := InstanceRef{Fleet: "repo", Instance: "alpha"}
			s.SetExpanded(ref, true)
			s.SetDiscovery(ref, []tmuxSession{
				{Name: "alpha~solo", Windows: 3},
				{Name: "alpha~grp", Windows: 2},
				{Name: "alpha~grp~ff00", Windows: 1},
			})
			return s
		}(),
		fleetPage: fp,
	}

	fp.buildRows(m)

	got := map[string]int{}
	for _, r := range fp.rows {
		if r.kind == rowSession {
			got[r.groupID] = r.tabCount
		}
	}
	// Single-session row carries its window count as the tab badge.
	if got["solo"] != 3 {
		t.Errorf("solo tabCount = %d, want 3", got["solo"])
	}
	// Multi-pane groups show a panes suffix instead — no tab badge.
	if got["grp"] != 0 {
		t.Errorf("group tabCount = %d, want 0", got["grp"])
	}
}

func tagTestModel(fp *fleetPage, inst *fleet.Instance, expanded bool) *model {
	store := NewSessionStore()
	if expanded {
		store.SetExpanded(InstanceRef{Fleet: "alpha", Instance: inst.Name}, true)
	}
	return &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		sessionStore: store,
		fleetPage:    fp,
	}
}

func TestBuildRowsInsertsTagRowUnderExpandedInstance(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, true)

	fp.buildRows(m)

	kinds := make([]rowKind, len(fp.rows))
	for i, r := range fp.rows {
		kinds[i] = r.kind
	}
	want := []rowKind{rowFleetHeader, rowInstance, rowInstanceTag, rowNewSession, rowSettings}
	if !slices.Equal(kinds, want) {
		t.Fatalf("row kinds = %v, want %v", kinds, want)
	}
}

func TestBuildRowsOmitsTagRowWhenNotExpanded(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, false)

	fp.buildRows(m)

	for _, r := range fp.rows {
		if r.kind == rowInstanceTag {
			t.Fatalf("tag row present for collapsed instance: %#v", fp.rows)
		}
	}
}

func TestBuildRowsOmitsTagRowWhenTagEmpty(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, true)

	fp.buildRows(m)

	for _, r := range fp.rows {
		if r.kind == rowInstanceTag {
			t.Fatalf("tag row present for untagged instance: %#v", fp.rows)
		}
	}
}

func TestMoveCursorSkipsTagRow(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowInstanceTag, fleetName: "alpha", instance: inst},
		{kind: rowNewSession, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}

	fp.cursor = 1
	fp.moveCursor(1)
	if fp.cursor != 3 {
		t.Fatalf("cursor = %d after moving down, want 3 (tag row skipped)", fp.cursor)
	}

	fp.moveCursor(-1)
	if fp.cursor != 1 {
		t.Fatalf("cursor = %d after moving up, want 1 (tag row skipped)", fp.cursor)
	}
}

func TestBuildRowsNudgesCursorOffTagRow(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, true)

	// Index 2 becomes the tag row once buildRows inserts it.
	fp.cursor = 2
	fp.buildRows(m)

	if fp.rows[fp.cursor].kind == rowInstanceTag {
		t.Fatalf("cursor resting on tag row at index %d", fp.cursor)
	}
	if fp.cursor != 3 {
		t.Fatalf("cursor = %d, want 3 (nudged to next selectable row)", fp.cursor)
	}
}

func TestViewFleetListRendersTagOnOwnLine(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, true)
	fp.buildRows(m)

	view := fp.viewFleetList(m)
	if !strings.Contains(view, "# refactor auth") {
		t.Fatalf("view missing tag line:\n%s", view)
	}
	for line := range strings.SplitSeq(view, "\n") {
		if strings.Contains(line, "agent-1") && strings.Contains(line, "refactor auth") {
			t.Fatalf("tag rendered on the instance line: %q", line)
		}
	}
}

func TestViewFleetListHidesTagWhenNotExpanded(t *testing.T) {
	inst := &fleet.Instance{Name: "agent-1", Status: fleet.StatusRunning, Tag: "refactor auth"}
	fp := newFleetPage()
	m := tagTestModel(fp, inst, false)
	fp.buildRows(m)

	view := fp.viewFleetList(m)
	if strings.Contains(view, "refactor auth") {
		t.Fatalf("tag visible for collapsed instance:\n%s", view)
	}
}

func TestPruneSavedGroupsKeepsSavedGroupWhenDiscoveryIsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	fp := newFleetPage()
	key := computeGroupKey("repo", "alpha", "abc123")
	fp.savedGroups[key] = savedGroup{
		GroupID:      "abc123",
		FleetName:    "repo",
		InstanceName: "alpha",
		Sessions:     []string{"alpha~abc123"},
		PaneCount:    1,
	}
	m := &model{
		st: &state.State{
			Fleets:       map[string]*fleet.Fleet{},
			GroupLayouts: map[string]state.GroupLayout{key: {GroupID: "abc123", FleetName: "repo", InstanceName: "alpha"}},
		},
		fleetPage: fp,
		sessionStore: func() *SessionStore {
			s := NewSessionStore()
			s.SetDiscovery(InstanceRef{Fleet: "repo", Instance: "alpha"}, nil)
			return s
		}(),
	}

	m.pruneSavedGroupsForInstance(InstanceRef{Fleet: "repo", Instance: "alpha"})

	if _, ok := m.fleetPage.savedGroups[key]; !ok {
		t.Fatal("saved group was pruned even though WSL discovery returned no live sessions")
	}
	if _, ok := m.st.GroupLayouts[key]; !ok {
		t.Fatal("state group layout was pruned even though WSL discovery returned no live sessions")
	}
}

func TestViewFleetListOmitsBranchItemWhenBranchIsUnavailable(t *testing.T) {
	inst := &fleet.Instance{
		Name:         "agent-1",
		Status:       fleet.StatusRunning,
		WorkspaceDir: "/workspace/alpha/agent-1",
	}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	view := fp.viewFleetList(m)
	if strings.Contains(view, "feature/status-line") {
		t.Fatalf("view unexpectedly contains branch item:\n%s", view)
	}
}

func TestViewFleetListShowsAgentWorkingIndicator(t *testing.T) {
	inst := &fleet.Instance{
		Name:         "agent-1",
		Status:       fleet.StatusRunning,
		ContainerID:  "abc123",
		WorkspaceDir: "/workspace/alpha/agent-1",
	}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		config: &state.Config{
			AgentSettings: state.AgentSettings{ToolSelection: state.AgentToolClaude},
		},
		runtime: map[string]*fleetgrpc.InstanceRuntime{
			"alpha/agent-1": {
				Fleet:         "alpha",
				Instance:      "agent-1",
				AgentTool:     fleetgrpc.AgentTool_AGENT_TOOL_CLAUDE,
				AgentActivity: fleetgrpc.AgentActivity_AGENT_ACTIVITY_WORKING,
			},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	view := fp.viewFleetList(m)
	if !strings.Contains(view, "\u25b6") || !strings.Contains(view, "Claude Code") {
		t.Fatalf("view missing working indicator:\n%s", view)
	}
}

func TestViewFleetListShowsAgentWaitingIndicator(t *testing.T) {
	inst := &fleet.Instance{
		Name:         "agent-1",
		Status:       fleet.StatusRunning,
		ContainerID:  "abc123",
		WorkspaceDir: "/workspace/alpha/agent-1",
	}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		config: &state.Config{
			AgentSettings: state.AgentSettings{ToolSelection: state.AgentToolClaude},
		},
		runtime: map[string]*fleetgrpc.InstanceRuntime{
			"alpha/agent-1": {
				Fleet:         "alpha",
				Instance:      "agent-1",
				AgentTool:     fleetgrpc.AgentTool_AGENT_TOOL_CLAUDE,
				AgentActivity: fleetgrpc.AgentActivity_AGENT_ACTIVITY_WAITING,
			},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	view := fp.viewFleetList(m)
	if !strings.Contains(view, "\u23f8") || !strings.Contains(view, "Claude Code") {
		t.Fatalf("view missing waiting indicator:\n%s", view)
	}

	// An active Claude question has its own indicator in the same column.
	m.runtime["alpha/agent-1"].AgentActivity = fleetgrpc.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_USER
	view = fp.viewFleetList(m)
	if !strings.Contains(view, "Question") || strings.Contains(view, "⏸ Claude Code") {
		t.Fatalf("view missing distinct question indicator:\n%s", view)
	}
}

func TestViewFleetListShowsAgentOffIndicator(t *testing.T) {
	inst := &fleet.Instance{
		Name:         "agent-1",
		Status:       fleet.StatusRunning,
		ContainerID:  "abc123",
		WorkspaceDir: "/workspace/alpha/agent-1",
	}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		config: &state.Config{
			AgentSettings: state.AgentSettings{ToolSelection: state.AgentToolClaude},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	view := fp.viewFleetList(m)
	if !strings.Contains(view, "idle") {
		t.Fatalf("view missing off/idle indicator:\n%s", view)
	}
	if strings.Contains(view, "\u25b6 Claude Code") || strings.Contains(view, "\u23f8") {
		t.Fatalf("not-running instance should not show working/waiting icon:\n%s", view)
	}
}

func TestViewFleetListNoAgentIndicatorForStoppedInstance(t *testing.T) {
	inst := &fleet.Instance{
		Name:         "agent-1",
		Status:       fleet.StatusStopped,
		ContainerID:  "abc123",
		WorkspaceDir: "/workspace/alpha/agent-1",
	}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		config: &state.Config{
			AgentSettings: state.AgentSettings{ToolSelection: state.AgentToolClaude},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	view := fp.viewFleetList(m)
	if strings.Contains(view, "Claude Code") || strings.Contains(view, "idle") {
		t.Fatalf("stopped instance should not have agent indicator:\n%s", view)
	}
}

// stubToggleInstance stubs both lifecycle seams the 's' shortcut dispatches
// (start/stop are separate server jobs now); record fires with the fleet +
// instance whenever either is invoked.
func stubToggleInstance(record func(fleetName, instanceName string)) func() {
	prevStart, prevStop := startInstanceRemote, stopInstanceRemote
	startInstanceRemote = func(fleetName, instanceName string) error {
		record(fleetName, instanceName)
		return nil
	}
	stopInstanceRemote = func(fleetName, instanceName string) error {
		record(fleetName, instanceName)
		return nil
	}
	return func() {
		startInstanceRemote, stopInstanceRemote = prevStart, prevStop
	}
}

func TestEditInstanceRenamesViaDisplayName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	inst := &fleet.Instance{Name: "agent-1", DisplayName: "agent-1", Status: fleet.StatusRunning}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		sessionStore: NewSessionStore(),
		fleetPage:    fp,
	}

	// Press 'e' on the instance row to open the edit dialog.
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})

	if fp.mode != viewAddInstance || !fp.addInst.editing {
		t.Fatalf("mode = %v, editing = %v; want viewAddInstance in edit mode", fp.mode, fp.addInst.editing)
	}
	if fp.dlg.row != addInstanceRowName {
		t.Fatalf("dialogRow = %d, want addInstanceRowName (%d)", fp.dlg.row, addInstanceRowName)
	}
	if got := fp.textInput.Value(); got != "agent-1" {
		t.Fatalf("prefilled input = %q, want %q", got, "agent-1")
	}

	// First Enter activates the name field, then type and submit with another Enter.
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.dlg.fieldActive {
		t.Fatalf("expected name field to activate after first enter")
	}
	fp.textInput.SetValue("auth-fix")
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})

	if fp.mode != viewNormal {
		t.Fatalf("mode after enter = %v, want viewNormal", fp.mode)
	}
	if inst.Name != "agent-1" {
		t.Fatalf("Name = %q, want %q (should be immutable)", inst.Name, "agent-1")
	}
	if inst.DisplayName != "auth-fix" {
		t.Fatalf("DisplayName = %q, want %q", inst.DisplayName, "auth-fix")
	}

	view := fp.viewFleetList(m)
	if !strings.Contains(view, "auth-fix") {
		t.Fatalf("rendered list missing new display name:\n%s", view)
	}
}

func TestEditInstanceRejectsEmptyName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	inst := &fleet.Instance{Name: "agent-1", DisplayName: "agent-1", Status: fleet.StatusRunning, Color: "red"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	// Activate the name field, then submit an empty value.
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.textInput.SetValue("   ")
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})

	if inst.DisplayName != "agent-1" {
		t.Fatalf("DisplayName = %q, want unchanged %q", inst.DisplayName, "agent-1")
	}
	if m.message != "Name cannot be empty" {
		t.Fatalf("message = %q, want rejection message", m.message)
	}
	if fp.mode != viewAddInstance {
		t.Fatalf("dialog closed prematurely; mode = %v", fp.mode)
	}
}

func TestEditInstanceRejectsNameWithSpaces(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	inst := &fleet.Instance{Name: "agent-1", DisplayName: "agent-1", Status: fleet.StatusRunning}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowInstance, fleetName: "alpha", instance: inst}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst}},
			},
		},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	// Activate the name field, then submit a value containing a space.
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.textInput.SetValue("auth fix")
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEnter})

	if inst.DisplayName != "agent-1" {
		t.Fatalf("DisplayName = %q, want unchanged %q", inst.DisplayName, "agent-1")
	}
	if !strings.Contains(m.message, "must not contain spaces") {
		t.Fatalf("message = %q, want spaces rejection message", m.message)
	}
	if fp.mode != viewAddInstance {
		t.Fatalf("dialog closed prematurely; mode = %v", fp.mode)
	}
}

// stubFleetSettingsSave makes the instant-save RPC a no-op for tests: the dialog
// mutates m.st in-memory before calling it, so a nil return means "saved" with
// no real RPC and no revert.
func stubFleetSettingsSave(t *testing.T) {
	t.Helper()
	orig := setFleetSettingsRemote
	setFleetSettingsRemote = func(string, fleet.FleetSettings, *fleet.FleetSettings) ([]string, error) { return nil, nil }
	t.Cleanup(func() { setFleetSettingsRemote = orig })
}

// TestEditFleetTogglesAndSavesSettings verifies that pressing 'e' on a fleet
// header opens the edit-fleet dialog and that toggling a row's boolean persists
// it IMMEDIATELY (instant-save), with esc just closing the already-saved dialog.
func TestEditFleetTogglesAndSavesSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{"alpha": f},
		},
		fleetPage: fp,
	}

	// Press 'e' on the fleet header to open the edit dialog.
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})

	if fp.mode != viewEditFleet {
		t.Fatalf("mode = %v, want viewEditFleet", fp.mode)
	}
	if fp.dlg.fleet != "alpha" {
		t.Fatalf("dlg.fleet = %q, want %q", fp.dlg.fleet, "alpha")
	}
	if fp.editFleet.claudeMount || fp.editFleet.codexMount {
		t.Fatalf("expected mounts off by default; got claude=%v codex=%v", fp.editFleet.claudeMount, fp.editFleet.codexMount)
	}

	// The agent mounts live under the collapsible Agents group (issue #184):
	// expand it, land on Claude and toggle, move down to Codex and toggle — each
	// toggle saves instantly.
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})

	if !fp.editFleet.claudeMount || !fp.editFleet.codexMount {
		t.Fatalf("after toggles: claude=%v codex=%v, want both true", fp.editFleet.claudeMount, fp.editFleet.codexMount)
	}
	// Instant-save: already persisted, no submit needed.
	if !f.Settings.ClaudeCodeMount || !f.Settings.CodexMount {
		t.Fatalf("settings not persisted instantly: %+v", f.Settings)
	}

	// Esc just closes the (already-saved) dialog.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.mode != viewNormal {
		t.Fatalf("mode after esc = %v, want viewNormal", fp.mode)
	}
}

// TestEditFleetSavesPreferFleetLaunch verifies the "Prefer Fleet Launch"
// checkbox toggles and persists to FleetSettings instantly.
func TestEditFleetSavesPreferFleetLaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if fp.editFleet.preferFleetLaunch {
		t.Fatalf("expected PreferFleetLaunch off by default")
	}

	// Navigate to the Prefer Fleet Launch row and toggle it — this
	// saves instantly.
	for fp.dlg.row != editFleetRowPreferFleetLaunch {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !fp.editFleet.preferFleetLaunch {
		t.Fatalf("toggle did not set editFleet.preferFleetLaunch")
	}

	if !f.Settings.PreferFleetLaunchEnabled() {
		t.Fatalf("Settings.PreferFleetLaunch = %v, want enabled (instant-save)", f.Settings.PreferFleetLaunch)
	}
}

func TestEditFleetTelemetryWhileAnotherClientEdits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m, fp := newAutomationModel(t)
	m.st.Fleets["alpha"].Settings.AutoStartTelemetry = true
	fp.openEditFleetDialog(m)
	// The daemon sends a new snapshot after another client turns it off.
	f := &fleet.Fleet{Name: "alpha"}
	m.st.Fleets["alpha"] = f
	visible := func() bool {
		return strings.Contains(ansi.Strip(fp.renderEditFleet(m)), "[x] Auto-start telemetry")
	}
	if visible() {
		t.Error("the open dialog still shows collection enabled")
	}
	fp.dlg.row = editFleetRowPreferFleetLaunch
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if f.Settings.AutoStartTelemetry {
		t.Error("an unrelated toggle re-enabled telemetry")
	}

	// Conversely, toggling telemetry must leave other watched fields alone.
	f.Settings.AutoStartTelemetry, f.Settings.FleetMCP = false, true
	fp.dlg.row = editFleetRowAutoStartTelemetry
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !f.Settings.AutoStartTelemetry || !f.Settings.FleetMCP || !visible() {
		t.Error("telemetry toggle overwrote another client's update")
	}

	setFleetSettingsRemote = func(_ string, next fleet.FleetSettings, prev *fleet.FleetSettings) ([]string, error) {
		if prev == nil || !prev.AutoStartTelemetry || next.AutoStartTelemetry || !next.FleetMCP {
			t.Error("save did not compare against the latest snapshot")
		}
		return nil, errors.New("conflict")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !f.Settings.AutoStartTelemetry || !visible() || !strings.Contains(m.message, "conflict") {
		t.Error("a refused change must restore the watched value and report the error")
	}
}

func TestEditFleetAutoStartTelemetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: f.Name}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{f.Name: f}}, fleetPage: fp}
	for _, on := range []bool{false, true} {
		fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
		for range fp.visibleEditFleetRows() {
			if fp.dlg.row == editFleetRowAutoStartTelemetry {
				break
			}
			fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		}
		row := "[ ] Auto-start telemetry"
		if on {
			row = "[x] Auto-start telemetry"
		}
		if fp.dlg.row != editFleetRowAutoStartTelemetry || !strings.Contains(ansi.Strip(fp.renderEditFleet(m)), row) {
			t.Fatal("missing or stale telemetry row")
		}
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
		if f.Settings.AutoStartTelemetry == on || f.Settings.PreferFleetLaunch != nil {
			t.Fatalf("unexpected settings after toggle: %+v", f.Settings)
		}
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if fp.dlg.row != editFleetRowLayouts {
			t.Fatal("Layouts should follow Auto-start telemetry")
		}
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	}
}

// navigateToClaudeRow expands the Agents section (assumes the dialog is already
// open, cursor on the Agents header) and lands the cursor on the Claude Code
// mount row. The agent-tool mounts moved into a collapsible Agents group in
// issue #184, so they are no longer reachable until that group is expanded.
func navigateToClaudeRow(t *testing.T, fp *fleetPage, m *model) {
	t.Helper()
	guard := 0
	for fp.dlg.row != editFleetRowAgents {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyUp})
		if guard++; guard > 20 {
			t.Fatal("never reached Agents header")
		}
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand
	if !fp.editFleet.agentsExpanded {
		t.Fatal("Agents section should expand on l")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown}) // into Claude row
	if fp.dlg.row != editFleetRowClaude {
		t.Fatalf("dialogRow = %d, want claude row", fp.dlg.row)
	}
}

// navigateToBuildkitRow opens (assumes already open) the dialog's Caching
// section and lands the cursor on the Buildkit row.
func navigateToBuildkitRow(t *testing.T, fp *fleetPage, m *model) {
	t.Helper()
	guard := 0
	for fp.dlg.row != editFleetRowCaching {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatal("never reached Caching header")
		}
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand
	if !fp.editFleet.cachingExpanded {
		t.Fatal("Caching section should expand on l")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown}) // into Buildkit row
	if fp.dlg.row != editFleetRowBuildkit {
		t.Fatalf("dialogRow = %d, want buildkit row", fp.dlg.row)
	}
}

// TestEditFleetSavesBuildkitServer verifies the "Buildkit server" checkbox
// (inside the Caching section) toggles and persists instantly, and that
// toggling it does NOT kick off home-dir detection (it is not a mount).
func TestEditFleetSavesBuildkitServer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if fp.editFleet.buildkitServer {
		t.Fatalf("expected BuildkitServer off by default")
	}

	navigateToBuildkitRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !fp.editFleet.buildkitServer {
		t.Fatalf("toggle did not set dialogBuildkitServer")
	}
	// Buildkit is not a home-dir mount, so toggling it must not start detection.
	if fp.editFleet.detecting {
		t.Fatalf("buildkit toggle should not kick off home-dir detection")
	}
	// Instant-save: persisted on toggle, no submit step.
	if !f.Settings.BuildkitServer {
		t.Fatalf("Settings.BuildkitServer = %v, want true (instant-save)", f.Settings.BuildkitServer)
	}
}

// TestEditFleetCachingExpandCollapse verifies the Caching section starts
// collapsed (hiding the Buildkit row) and expands/collapses with l/h.
func TestEditFleetCachingExpandCollapse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if fp.editFleet.cachingExpanded {
		t.Fatal("Caching should start collapsed")
	}
	if slices.Contains(fp.visibleEditFleetRows(), editFleetRowBuildkit) {
		t.Fatal("Buildkit row should be hidden while Caching is collapsed")
	}
	for fp.dlg.row != editFleetRowCaching {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.cachingExpanded || !slices.Contains(fp.visibleEditFleetRows(), editFleetRowBuildkit) {
		t.Fatal("l should expand Caching and reveal the Buildkit row")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if fp.editFleet.cachingExpanded {
		t.Fatal("h should collapse Caching")
	}
}

// TestEditFleetAgentsExpandCollapse verifies the Agents section starts collapsed
// (hiding the agent-tool rows), opens with the cursor on its header, expands /
// collapses with l/h, and leaves GitHub CLI as a top-level row (issue #184).
func TestEditFleetAgentsExpandCollapse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if fp.editFleet.agentsExpanded {
		t.Fatal("Agents should start collapsed")
	}
	if fp.dlg.row != editFleetRowAgents {
		t.Fatalf("dialogRow = %d, want Agents header on open", fp.dlg.row)
	}
	if slices.Contains(fp.visibleEditFleetRows(), editFleetRowClaude) {
		t.Fatal("Claude row should be hidden while Agents is collapsed")
	}
	// GitHub CLI is a top-level row, navigable regardless of the Agents state.
	if !slices.Contains(fp.visibleEditFleetRows(), editFleetRowGh) {
		t.Fatal("GitHub CLI mount should remain a top-level row")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.agentsExpanded || !slices.Contains(fp.visibleEditFleetRows(), editFleetRowClaude) {
		t.Fatal("l should expand Agents and reveal the Claude row")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if fp.editFleet.agentsExpanded {
		t.Fatal("h should collapse Agents")
	}
}

// TestEditFleetDeleteCacheButtonHiddenWhenOff verifies the Delete-cache button
// is not reachable while Buildkit is disabled.
func TestEditFleetDeleteCacheButtonHiddenWhenOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToBuildkitRow(t, fp, m) // buildkit is OFF
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if fp.editFleet.cacheButtonFocused {
		t.Fatal("l must not focus the delete-cache button when Buildkit is off")
	}
}

// TestEditFleetDeleteCacheButtonFlow drives the full button interaction:
// focus → arm confirm → wipe (async) → done.
func TestEditFleetDeleteCacheButtonFlow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	var deleted string
	origDel := deleteBuildkitCacheRemote
	deleteBuildkitCacheRemote = func(fleetName string) error { deleted = fleetName; return nil }
	t.Cleanup(func() { deleteBuildkitCacheRemote = origDel })

	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToBuildkitRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace}) // enable buildkit → button appears
	if !fp.editFleet.buildkitServer {
		t.Fatal("buildkit not enabled")
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // focus button
	if !fp.editFleet.cacheButtonFocused {
		t.Fatal("l should focus the delete-cache button")
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // arm inline confirm
	if !fp.editFleet.deleteCacheConfirm || fp.editFleet.deleting {
		t.Fatalf("first enter should only arm confirm; confirm=%v deleting=%v", fp.editFleet.deleteCacheConfirm, fp.editFleet.deleting)
	}

	cmd := fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // confirm → wipe
	if fp.editFleet.deleteCacheConfirm {
		t.Fatal("confirm should clear once the wipe starts")
	}
	if !fp.editFleet.deleting {
		t.Fatal("deletingCache should be set while the wipe runs")
	}
	if cmd == nil {
		t.Fatal("expected a delete-cache command")
	}
	done, ok := cmd().(deleteCacheDoneMsg)
	if !ok {
		t.Fatal("delete cmd did not return deleteCacheDoneMsg")
	}
	if deleted != "alpha" {
		t.Fatalf("delete RPC called for %q, want alpha", deleted)
	}
	fp.handleDeleteCacheDone(m, done)
	if fp.editFleet.deleting {
		t.Fatal("deletingCache should clear after the wipe completes")
	}
}

// navigateToFirstPresetRow opens the Layouts section and lands the cursor on
// the first existing preset row.
func navigateToFirstPresetRow(t *testing.T, fp *fleetPage, m *model) {
	t.Helper()
	guard := 0
	for fp.dlg.row != editFleetRowLayouts {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatal("never reached Layouts header")
		}
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand
	if !fp.editFleet.layoutsExpanded {
		t.Fatal("Layouts section should expand on l")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown}) // into the first preset row
	if fp.dlg.row != editFleetRowLayoutPresetBase {
		t.Fatalf("dialogRow = %d, want first preset row", fp.dlg.row)
	}
}

// TestEditFleetPresetRemoveButtonFlow verifies the [remove] button on a preset
// row behaves like the Caching [Delete cache] button: dim until the →/l
// sub-cursor lands on it, Enter there arms a confirm, and a second Enter
// removes — so selecting the row alone never looks armed.
func TestEditFleetPresetRemoveButtonFlow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{
		LayoutPresets: []fleet.LayoutPreset{{Name: "app-run", PaneCommands: []string{"htop"}}},
	}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToFirstPresetRow(t, fp, m)

	// Selecting the row must NOT focus (or arm) the remove button.
	if fp.editFleet.presetRemoveFocused {
		t.Fatal("remove button should not be focused just by selecting the row")
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // → focus the button
	if !fp.editFleet.presetRemoveFocused {
		t.Fatal("l should focus the remove button")
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // first enter: arm
	if !fp.editFleet.presetRemoveConfirm {
		t.Fatal("first enter on the remove button should arm the confirm")
	}
	if len(fp.editFleet.layoutPresets) != 1 {
		t.Fatalf("preset removed before confirm: %d", len(fp.editFleet.layoutPresets))
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // second enter: remove
	if len(fp.editFleet.layoutPresets) != 0 {
		t.Fatalf("preset not removed after confirm: %d", len(fp.editFleet.layoutPresets))
	}
}

// TestEditFleetPresetRowEnterEdits verifies Enter on a preset row (sub-cursor
// not on [remove]) opens the editor, and ←/h clears the remove sub-cursor.
func TestEditFleetPresetRowEnterEdits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{
		LayoutPresets: []fleet.LayoutPreset{{Name: "app-run", PaneCommands: []string{"htop"}}},
	}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToFirstPresetRow(t, fp, m)

	// → then ← clears the sub-cursor back to the row.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if fp.editFleet.presetRemoveFocused {
		t.Fatal("h should clear the remove sub-cursor")
	}

	// Enter on the row (not the button) opens the editor.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if fp.mode != viewLayoutPreset || fp.lpFlow == nil {
		t.Fatalf("enter on the preset row should open the editor; mode=%v lpFlow=%v", fp.mode, fp.lpFlow)
	}
}

// presetNames extracts the ordered names of the working preset list, the order
// that drives layout cycling.
func presetNames(presets []fleet.LayoutPreset) []string {
	names := make([]string, len(presets))
	for i, p := range presets {
		names[i] = p.Name
	}
	return names
}

// TestEditFleetPresetMoveReorders verifies the [move] button: →/l reaches it
// past [remove], Enter starts the reorder sub-mode, and j/k then drag the
// focused preset (cursor following it), changing the persisted cycling order.
func TestEditFleetPresetMoveReorders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{
		LayoutPresets: []fleet.LayoutPreset{
			{Name: "a", PaneCommands: []string{"htop"}},
			{Name: "b", PaneCommands: []string{"top"}},
			{Name: "c", PaneCommands: []string{"vi"}},
		},
	}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToFirstPresetRow(t, fp, m) // cursor on "a"

	// →/l walks the sub-cursor row → [remove] → [move].
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.presetRemoveFocused {
		t.Fatal("first l should focus the remove button")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.presetMoveFocused || fp.editFleet.presetRemoveFocused {
		t.Fatalf("second l should focus the move button; move=%v remove=%v", fp.editFleet.presetMoveFocused, fp.editFleet.presetRemoveFocused)
	}

	// Enter starts the reorder sub-mode (does NOT open the editor).
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.editFleet.presetMoving {
		t.Fatal("enter on the move button should start the reorder sub-mode")
	}
	if fp.mode != viewEditFleet {
		t.Fatalf("enter on the move button must not open the editor; mode=%v", fp.mode)
	}

	// Drag "a" down one slot; the cursor follows it to the new position.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := presetNames(fp.editFleet.layoutPresets); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("after one down move, order = %v, want [b a c]", got)
	}
	if fp.dlg.row != editFleetRowLayoutPresetBase+1 {
		t.Fatalf("cursor should follow the moved preset to slot 1; dialogRow=%d", fp.dlg.row)
	}
	if !fp.editFleet.presetMoving {
		t.Fatal("still dragging — the sub-mode should stay active across moves")
	}

	// Drag it down once more: [b c a].
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := presetNames(fp.editFleet.layoutPresets); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("after second down move, order = %v, want [b c a]", got)
	}

	// Enter commits by leaving the sub-mode; the reordered list is persisted.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if fp.editFleet.presetMoving {
		t.Fatal("enter should leave the reorder sub-mode")
	}
	if got := presetNames(f.Settings.LayoutPresets); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("persisted order = %v, want [b c a]", got)
	}
}

// TestEditFleetPresetMoveAtTopEdgeNoop verifies dragging the first preset up is
// a no-op (it stays put) and does not exit the reorder sub-mode.
func TestEditFleetPresetMoveAtTopEdgeNoop(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{
		LayoutPresets: []fleet.LayoutPreset{
			{Name: "a", PaneCommands: []string{"htop"}},
			{Name: "b", PaneCommands: []string{"top"}},
		},
	}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToFirstPresetRow(t, fp, m) // cursor on "a" (top)

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // [remove]
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // [move]
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})                     // start moving

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyUp}) // up at the top edge
	if got := presetNames(fp.editFleet.layoutPresets); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("up at the top edge should be a no-op; order = %v", got)
	}
	if fp.dlg.row != editFleetRowLayoutPresetBase {
		t.Fatalf("cursor should stay on the top preset; dialogRow=%d", fp.dlg.row)
	}
	if !fp.editFleet.presetMoving {
		t.Fatal("an edge no-op must not leave the reorder sub-mode")
	}

	// esc leaves the sub-mode without closing the dialog.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.editFleet.presetMoving {
		t.Fatal("esc should leave the reorder sub-mode")
	}
	if fp.mode != viewEditFleet {
		t.Fatalf("esc while dragging should not close the dialog; mode=%v", fp.mode)
	}
}

// TestCreateSessionBlankNameWithTemplateUsesTemplateName verifies that creating
// a session from a selected template with no name typed defaults the session
// name to the template's name (not the generic "session-N").
func TestCreateSessionBlankNameWithTemplateUsesTemplateName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{{Name: "i1"}}}
	fp := newFleetPage()
	fp.dlg.fleet = "alpha"
	fp.dlg.inst = "i1"
	fp.newSession.presets = []fleet.LayoutPreset{{Name: "app-run", PaneCommands: []string{"htop", "top"}}}
	fp.newSession.presetIdx = 0
	fp.textInput.SetValue("") // no name entered
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp, sessionStore: NewSessionStore()}

	cmd := fp.saveCreateSession(m)
	if cmd == nil {
		t.Fatal("expected a create command")
	}
	if !strings.Contains(m.message, "app-run") || strings.Contains(m.message, "session-") {
		t.Fatalf("blank name with a template should default to the template name; message=%q", m.message)
	}
}

// TestCreateSessionBlankNameNoTemplateAutoNames verifies the existing behavior
// is unchanged when no template is selected: a blank name auto-generates one.
func TestCreateSessionBlankNameNoTemplateAutoNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{{Name: "i1"}}}
	fp := newFleetPage()
	fp.dlg.fleet = "alpha"
	fp.dlg.inst = "i1"
	fp.newSession.presetIdx = -1 // no template selected
	fp.textInput.SetValue("")
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp, sessionStore: NewSessionStore()}

	fp.saveCreateSession(m)
	if !strings.Contains(m.message, "session-") {
		t.Fatalf("blank name without a template should auto-name; message=%q", m.message)
	}
}

// TestEditFleetDeleteCacheError surfaces the failure path: a failed wipe clears
// the in-flight flag and reports the error to the user.
func TestEditFleetDeleteCacheError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fp := newFleetPage()
	fp.dlg.fleet = "alpha"
	fp.editFleet.deleting = true
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": {Name: "alpha"}}}, fleetPage: fp}

	fp.handleDeleteCacheDone(m, deleteCacheDoneMsg{fleet: "alpha", err: errors.New("docker daemon unavailable")})

	if fp.editFleet.deleting {
		t.Fatal("deletingCache should clear even on error")
	}
	if !strings.Contains(m.message, "docker daemon unavailable") {
		t.Fatalf("message = %q, want it to surface the error", m.message)
	}
}

// TestEditFleetDeleteCacheConfirmEscCancels verifies esc cancels an armed
// confirm without closing the dialog or wiping.
func TestEditFleetDeleteCacheConfirmEscCancels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToBuildkitRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})                     // enable
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // focus button
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})                     // arm confirm

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc}) // cancel confirm
	if fp.editFleet.deleteCacheConfirm {
		t.Fatal("esc should cancel the armed confirm")
	}
	if fp.mode != viewEditFleet {
		t.Fatal("esc on an armed confirm should NOT close the dialog")
	}
}

// TestEditFleetHomedirDetectedFillsEmptyInput verifies the success
// path of auto-detection: when the result arrives and the user has
// not typed anything, the home-dir input is populated.
func TestEditFleetHomedirDetectedFillsEmptyInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Remote: "git@example.com:org/repo.git"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace}) // toggle Claude → kicks detect
	if !fp.editFleet.detecting {
		t.Fatalf("expected dialogDetecting to be true after toggle-on")
	}

	fp.handleHomedirDetected(m, homedirDetectedMsg{fleetName: "alpha", homeDir: "/home/node"})

	if fp.editFleet.detecting {
		t.Fatalf("dialogDetecting still true after result arrived")
	}
	if got := fp.homedirInput.Value(); got != "/home/node" {
		t.Fatalf("homedirInput = %q, want %q", got, "/home/node")
	}
}

// TestEditFleetHomedirDetectedRespectsUserInput verifies that an
// auto-detected value is discarded when the user has already typed
// something into the home-dir field.
func TestEditFleetHomedirDetectedRespectsUserInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Remote: "git@example.com:org/repo.git"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace}) // toggle Claude → kicks detect
	fp.homedirInput.SetValue("/custom/path")              // simulate user typing while detect runs

	fp.handleHomedirDetected(m, homedirDetectedMsg{fleetName: "alpha", homeDir: "/home/node"})

	if got := fp.homedirInput.Value(); got != "/custom/path" {
		t.Fatalf("homedirInput = %q, want unchanged %q", got, "/custom/path")
	}
}

// TestEditFleetHomedirDetectedIgnoresStaleFleet verifies that a
// detection result for a fleet other than the one currently being
// edited is dropped, so closing one dialog and opening another never
// has cross-talk.
func TestEditFleetHomedirDetectedIgnoresStaleFleet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Remote: "git@example.com:org/repo.git"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})

	// Result for a different fleet — must be ignored, and must not
	// clear our in-flight flag.
	fp.handleHomedirDetected(m, homedirDetectedMsg{fleetName: "beta", homeDir: "/wrong"})

	if got := fp.homedirInput.Value(); got != "" {
		t.Fatalf("homedirInput = %q, want empty", got)
	}
	if !fp.editFleet.detecting {
		t.Fatalf("dialogDetecting cleared by stale-fleet result; should remain true")
	}
}

// TestEditFleetSavesHomedir verifies the home-dir text field is persisted to
// FleetSettings when the user commits the edit (Enter within the field), under
// the instant-save model.
func TestEditFleetSavesHomedir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Remote: "git@example.com:org/repo.git"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	// Navigate to the Home dir row and open the field.
	for fp.dlg.row != editFleetRowHomeDir {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // activate field
	if !fp.dlg.fieldActive {
		t.Fatal("expected home-dir field active after enter")
	}
	fp.homedirInput.SetValue("/opt/agent")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // commit → instant-save

	if fp.dlg.fieldActive {
		t.Fatal("field should be inactive after commit")
	}
	if f.Settings.HomeDir != "/opt/agent" {
		t.Fatalf("Settings.HomeDir = %q, want %q", f.Settings.HomeDir, "/opt/agent")
	}
}

// TestEditFleetEscKeepsInstantSaves verifies the instant-save contract: a toggle
// persists immediately, and esc just closes the dialog WITHOUT discarding it.
func TestEditFleetEscKeepsInstantSaves(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{"alpha": f},
		},
		fleetPage: fp,
	}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace}) // toggle claude on → saved now
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})   // just closes

	if fp.mode != viewNormal {
		t.Fatalf("mode after esc = %v, want viewNormal", fp.mode)
	}
	if !f.Settings.ClaudeCodeMount {
		t.Fatalf("ClaudeCodeMount = false; instant-save toggle must persist through esc")
	}
}

// TestEditFleetPreservesPFLNilOnUnrelatedEdit verifies instant-save does NOT
// collapse a "never asked" (nil) PreferFleetLaunch into an explicit value when
// the user edits an unrelated setting.
func TestEditFleetPreservesPFLNilOnUnrelatedEdit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha"} // PreferFleetLaunch nil (never asked)
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToClaudeRow(t, fp, m)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace}) // toggle Claude (unrelated)

	if !f.Settings.ClaudeCodeMount {
		t.Fatal("claude mount not persisted")
	}
	if f.Settings.PreferFleetLaunch != nil {
		t.Fatalf("PreferFleetLaunch collapsed to %v on unrelated edit; want nil", *f.Settings.PreferFleetLaunch)
	}
}

// TestEditFleetPFLSetFlagRevertedOnSaveFailure guards the tri-state invariant
// across a FAILED PreferFleetLaunch toggle: the set-flag must revert so a later
// unrelated (successful) save does not collapse the nil tri-state.
func TestEditFleetPFLSetFlagRevertedOnSaveFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	failNext := false
	orig := setFleetSettingsRemote
	setFleetSettingsRemote = func(string, fleet.FleetSettings, *fleet.FleetSettings) ([]string, error) {
		if failNext {
			return nil, errors.New("simulated save failure")
		}
		return nil, nil
	}
	t.Cleanup(func() { setFleetSettingsRemote = orig })

	f := &fleet.Fleet{Name: "alpha"} // PreferFleetLaunch nil
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	for fp.dlg.row != editFleetRowPreferFleetLaunch {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}

	// Toggle PFL with a save that fails — must revert both the value and the flag.
	failNext = true
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	failNext = false
	if fp.editFleet.preferFleetLaunch {
		t.Fatal("editFleet.preferFleetLaunch should revert after a failed save")
	}
	if fp.editFleet.preferFleetLaunchSet {
		t.Fatal("editFleet.preferFleetLaunchSet should revert to false after a failed save")
	}

	// An unrelated, successful edit must still leave the nil tri-state intact.
	fp.dlg.row = editFleetRowClaude
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !f.Settings.ClaudeCodeMount {
		t.Fatal("claude mount not persisted")
	}
	if f.Settings.PreferFleetLaunch != nil {
		t.Fatalf("PreferFleetLaunch collapsed to %v after a failed PFL toggle; want nil", *f.Settings.PreferFleetLaunch)
	}
}

// TestEditFleetHomedirEscDiscards verifies that esc inside the home-dir field
// discards the uncommitted edit and restores the saved value (instant-save only
// commits on Enter).
func TestEditFleetHomedirEscDiscards(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{HomeDir: "/home/node"}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	for fp.dlg.row != editFleetRowHomeDir {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter}) // activate field
	fp.homedirInput.SetValue("/opt/agent")                // uncommitted edit
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})   // discard

	if fp.dlg.fieldActive {
		t.Fatal("field should be inactive after esc")
	}
	if got := fp.homedirInput.Value(); got != "/home/node" {
		t.Fatalf("home-dir input = %q after esc-discard, want restored %q", got, "/home/node")
	}
	if f.Settings.HomeDir != "/home/node" {
		t.Fatalf("Settings.HomeDir = %q, want unchanged %q", f.Settings.HomeDir, "/home/node")
	}
}

// TestAddFleetInspectedPresentAddsFleet verifies the happy path: an
// inspection that finds a devcontainer.json persists the fleet and
// dismisses the dialog.
func TestAddFleetInspectedPresentAddsFleet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	fp := newFleetPage()
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{}},
		fleetPage: fp,
	}

	fp.mode = viewAddFleetInspecting
	fp.addFleet.pendingFleetName = "alpha"
	fp.addFleet.pendingRepoURL = "git@example.com:org/alpha.git"

	fp.handleDevcontainerInspected(m, devcontainerInspectedMsg{
		fleetName:       "alpha",
		hasDevcontainer: true,
	})

	if fp.mode != viewNormal {
		t.Fatalf("mode = %v, want viewNormal", fp.mode)
	}
	if _, ok := m.st.Fleets["alpha"]; !ok {
		t.Fatalf("expected fleet alpha to be persisted")
	}
	if fp.addFleet.pendingFleetName != "" || fp.addFleet.pendingRepoURL != "" {
		t.Fatalf("pending fields not cleared: %q %q", fp.addFleet.pendingFleetName, fp.addFleet.pendingRepoURL)
	}
}

// TestAddFleetInspectedMissingShowsDialog verifies that a "no
// devcontainer" result switches to the choice dialog rather than
// silently persisting the fleet.
func TestAddFleetInspectedMissingShowsDialog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	fp := newFleetPage()
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{}},
		fleetPage: fp,
	}

	fp.mode = viewAddFleetInspecting
	fp.addFleet.pendingFleetName = "alpha"
	fp.addFleet.pendingRepoURL = "git@example.com:org/alpha.git"

	fp.handleDevcontainerInspected(m, devcontainerInspectedMsg{
		fleetName:       "alpha",
		hasDevcontainer: false,
	})

	if fp.mode != viewAddFleetNoDevcontainer {
		t.Fatalf("mode = %v, want viewAddFleetNoDevcontainer", fp.mode)
	}
	if _, ok := m.st.Fleets["alpha"]; ok {
		t.Fatalf("fleet was persisted before user chose Abort/Setup")
	}
	// Pending fields must survive — the no-devcontainer dialog reads
	// them to know which fleet to add/launch the agent for.
	if fp.addFleet.pendingFleetName != "alpha" {
		t.Fatalf("pending fleet name dropped: %q", fp.addFleet.pendingFleetName)
	}
}

// TestAddFleetNoDevcontainerAbortDoesNotPersist verifies that the
// default Abort action — covered by [a], [n], [enter], and [esc] —
// leaves no trace of the fleet in state.
func TestAddFleetNoDevcontainerAbortDoesNotPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	for _, key := range []string{"a", "n", "esc", "enter"} {
		fp := newFleetPage()
		m := &model{
			st:        &state.State{Fleets: map[string]*fleet.Fleet{}},
			fleetPage: fp,
		}
		fp.mode = viewAddFleetNoDevcontainer
		fp.addFleet.pendingFleetName = "alpha"
		fp.addFleet.pendingRepoURL = "git@example.com:org/alpha.git"

		var keyMsg tea.KeyMsg
		switch key {
		case "esc":
			keyMsg = tea.KeyMsg{Type: tea.KeyEsc}
		case "enter":
			keyMsg = tea.KeyMsg{Type: tea.KeyEnter}
		default:
			keyMsg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
		}

		fp.updateAddFleetNoDevcontainer(m, keyMsg)

		if fp.mode != viewNormal {
			t.Fatalf("key %q: mode = %v, want viewNormal", key, fp.mode)
		}
		if _, ok := m.st.Fleets["alpha"]; ok {
			t.Fatalf("key %q: fleet was added by Abort path", key)
		}
		if fp.addFleet.pendingFleetName != "" {
			t.Fatalf("key %q: pending fields not cleared", key)
		}
	}
}

// TestAddFleetInspectStaleResultDropped verifies a result for a
// different fleet (the user dismissed the dialog and started a new
// one in the meantime) is ignored.
func TestAddFleetInspectStaleResultDropped(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	fp := newFleetPage()
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{}},
		fleetPage: fp,
	}
	fp.mode = viewAddFleetInspecting
	fp.addFleet.pendingFleetName = "beta"
	fp.addFleet.pendingRepoURL = "git@example.com:org/beta.git"

	// Result is for "alpha" — must not mutate state or change the mode.
	fp.handleDevcontainerInspected(m, devcontainerInspectedMsg{
		fleetName:       "alpha",
		hasDevcontainer: true,
	})

	if fp.mode != viewAddFleetInspecting {
		t.Fatalf("mode changed to %v on stale result", fp.mode)
	}
	if _, ok := m.st.Fleets["alpha"]; ok {
		t.Fatalf("stale result persisted unexpected fleet")
	}
}

func TestAddInstanceDialogVimKeysRespectActiveField(t *testing.T) {
	fp := newFleetPage()
	fp.mode = viewAddInstance
	fp.dlg.fleet = "alpha"
	fp.addInst.target = fleet.DeployTarget{Backend: fleet.BackendDevcontainer}
	fp.addInst.color = instanceColorWhite
	fp.dlg.row = addInstanceRowName
	fp.dlg.fieldActive = true
	fp.textInput.Focus()
	m := &model{}

	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if got := fp.textInput.Value(); got != "k" {
		t.Fatalf("active name input = %q, want k", got)
	}
	if fp.dlg.row != addInstanceRowName {
		t.Fatalf("dialogRow moved while input active: got %d", fp.dlg.row)
	}

	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.dlg.fieldActive {
		t.Fatal("dialogFieldActive should be false after esc from active field")
	}

	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != addInstanceRowBranch {
		t.Fatalf("dialogRow = %d, want branch row", fp.dlg.row)
	}
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != addInstanceRowColor {
		t.Fatalf("dialogRow = %d, want color row", fp.dlg.row)
	}
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if fp.addInst.color != "red" {
		t.Fatalf("dialogColor = %q, want red after l", fp.addInst.color)
	}
	fp.updateAddInstance(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if fp.mode != viewNormal {
		t.Fatalf("mode after q = %v, want viewNormal", fp.mode)
	}
}

func TestEditFleetDialogVimKeysAndActiveHomedir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	stubFleetSettingsSave(t)
	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{}}
	fp := newFleetPage()
	fp.mode = viewEditFleet
	fp.dlg.fleet = "alpha"
	fp.dlg.row = editFleetRowAgents
	m := &model{
		st:        &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}},
		fleetPage: fp,
	}

	// Expand the Agents group so its agent-tool rows become navigable; j moves
	// down through them, then on to the flat rows; l toggles the focused checkbox.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand Agents
	if !fp.editFleet.agentsExpanded {
		t.Fatal("l should expand the Agents group")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowClaude {
		t.Fatalf("dialogRow = %d, want claude row", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowCodex {
		t.Fatalf("dialogRow = %d, want codex row", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.codexMount {
		t.Fatal("l should toggle selected codex row")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowAuggie {
		t.Fatalf("dialogRow = %d, want auggie row", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.auggieMount {
		t.Fatal("l should toggle selected auggie row")
	}
	// The Fleet MCP toggle sits right under the Agents group: off until
	// toggled, saved with the fleet's settings, with its warning on its row.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowFleetMCP {
		t.Fatalf("dialogRow = %d, want fleet MCP row", fp.dlg.row)
	}
	if view := fp.renderEditFleet(m); !strings.Contains(view, "[ ] Fleet MCP  ⚠ exposes full control") {
		t.Fatalf("the selected Fleet MCP row should read off, with its warning beside it:\n%s", view)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.fleetMCP || !f.Settings.FleetMCP {
		t.Fatal("l should toggle the Fleet MCP on and save it to the fleet's settings")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowGh {
		t.Fatalf("dialogRow = %d, want gh row", fp.dlg.row)
	}
	if view := fp.renderEditFleet(m); !strings.Contains(view, "[x] Fleet MCP  ⚠ exposes full control") {
		t.Fatalf("on and not selected, the Fleet MCP row keeps its warning:\n%s", view)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !fp.editFleet.ghMount {
		t.Fatal("l should toggle selected gh row")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if fp.dlg.row != editFleetRowHomeDir {
		t.Fatalf("dialogRow = %d, want home-dir row", fp.dlg.row)
	}

	// Enter activates the home-dir field; typing routes into it; esc discards.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.dlg.fieldActive {
		t.Fatal("enter on home-dir row should activate text field")
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if got := fp.homedirInput.Value(); got != "k" {
		t.Fatalf("active home-dir input = %q, want k", got)
	}
	if fp.dlg.row != editFleetRowHomeDir {
		t.Fatalf("dialogRow moved while home-dir active: got %d", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.dlg.fieldActive {
		t.Fatal("esc should leave the home-dir field")
	}

	// k now navigates UP (field inactive): home-dir → gh → fleet MCP → auggie.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if fp.dlg.row != editFleetRowGh {
		t.Fatalf("dialogRow = %d, want gh row after inactive k", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if fp.dlg.row != editFleetRowFleetMCP {
		t.Fatalf("dialogRow = %d, want fleet MCP row after second inactive k", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if fp.dlg.row != editFleetRowAuggie {
		t.Fatalf("dialogRow = %d, want auggie row after third inactive k", fp.dlg.row)
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if fp.mode != viewNormal {
		t.Fatalf("mode after q = %v, want viewNormal", fp.mode)
	}
}

// TestMoveCursorToInstanceSkipsBetweenInstances verifies that shift-jump
// navigation lands on the next instance row, skipping sessions, headers,
// and settings rows in between.
func TestMoveCursorToInstanceSkipsBetweenInstances(t *testing.T) {
	inst1 := &fleet.Instance{Name: "agent-1"}
	inst2 := &fleet.Instance{Name: "agent-2"}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},                                 // 0
		{kind: rowInstance, fleetName: "alpha", instance: inst1},                   // 1
		{kind: rowSession, fleetName: "alpha", instance: inst1, sessionName: "s1"}, // 2
		{kind: rowSession, fleetName: "alpha", instance: inst1, sessionName: "s2"}, // 3
		{kind: rowNewSession, fleetName: "alpha", instance: inst1},                 // 4
		{kind: rowInstance, fleetName: "alpha", instance: inst2},                   // 5
		{kind: rowSettings}, // 6
	}

	// Forward: from instance 1 should jump to instance 2.
	fp.cursor = 1
	fp.moveCursorToInstance(1)
	if fp.cursor != 5 {
		t.Fatalf("forward from instance: cursor = %d, want 5", fp.cursor)
	}

	// Forward: from a session row under instance 1 should also jump to instance 2.
	fp.cursor = 3
	fp.moveCursorToInstance(1)
	if fp.cursor != 5 {
		t.Fatalf("forward from session: cursor = %d, want 5", fp.cursor)
	}

	// Backward: from instance 2 should jump to instance 1.
	fp.cursor = 5
	fp.moveCursorToInstance(-1)
	if fp.cursor != 1 {
		t.Fatalf("backward from instance: cursor = %d, want 1", fp.cursor)
	}

	// Backward: from a session row under instance 1 should jump back to instance 1.
	fp.cursor = 3
	fp.moveCursorToInstance(-1)
	if fp.cursor != 1 {
		t.Fatalf("backward from session: cursor = %d, want 1", fp.cursor)
	}
}

// TestMoveCursorToInstanceWraps verifies wrap-around in both directions when
// the cursor would otherwise run past the ends of the row list.
func TestMoveCursorToInstanceWraps(t *testing.T) {
	inst1 := &fleet.Instance{Name: "agent-1"}
	inst2 := &fleet.Instance{Name: "agent-2"}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},               // 0
		{kind: rowInstance, fleetName: "alpha", instance: inst1}, // 1
		{kind: rowInstance, fleetName: "alpha", instance: inst2}, // 2
		{kind: rowSettings}, // 3
	}

	// Forward from last instance wraps past settings/header to first instance.
	fp.cursor = 2
	fp.moveCursorToInstance(1)
	if fp.cursor != 1 {
		t.Fatalf("forward wrap: cursor = %d, want 1", fp.cursor)
	}

	// Backward from first instance wraps past header/settings to last instance.
	fp.cursor = 1
	fp.moveCursorToInstance(-1)
	if fp.cursor != 2 {
		t.Fatalf("backward wrap: cursor = %d, want 2", fp.cursor)
	}

	// Forward from settings row (after the last instance) wraps to first instance.
	fp.cursor = 3
	fp.moveCursorToInstance(1)
	if fp.cursor != 1 {
		t.Fatalf("forward wrap from settings: cursor = %d, want 1", fp.cursor)
	}

	// Backward from header row (before the first instance) wraps to last instance.
	fp.cursor = 0
	fp.moveCursorToInstance(-1)
	if fp.cursor != 2 {
		t.Fatalf("backward wrap from header: cursor = %d, want 2", fp.cursor)
	}
}

// TestMoveCursorToInstanceNoInstances verifies the cursor is left untouched
// when there are no instance rows to jump to (e.g. all fleets collapsed).
func TestMoveCursorToInstanceNoInstances(t *testing.T) {
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowFleetHeader, fleetName: "beta"},
		{kind: rowSettings},
	}

	fp.cursor = 1
	fp.moveCursorToInstance(1)
	if fp.cursor != 1 {
		t.Fatalf("no instances forward: cursor = %d, want 1", fp.cursor)
	}
	fp.moveCursorToInstance(-1)
	if fp.cursor != 1 {
		t.Fatalf("no instances backward: cursor = %d, want 1", fp.cursor)
	}
}

// TestUpdateNormalShiftJumpKeys verifies that capital J/K and shift+arrow
// keys dispatch to moveCursorToInstance via updateNormal.
func TestUpdateNormalShiftJumpKeys(t *testing.T) {
	inst1 := &fleet.Instance{Name: "agent-1"}
	inst2 := &fleet.Instance{Name: "agent-2"}
	fp := newFleetPage()
	fp.rows = []row{
		{kind: rowFleetHeader, fleetName: "alpha"},
		{kind: rowInstance, fleetName: "alpha", instance: inst1},
		{kind: rowSession, fleetName: "alpha", instance: inst1, sessionName: "s1"},
		{kind: rowInstance, fleetName: "alpha", instance: inst2},
		{kind: rowSettings},
	}
	m := &model{
		st: &state.State{
			Fleets: map[string]*fleet.Fleet{
				"alpha": {Name: "alpha", Instances: []*fleet.Instance{inst1, inst2}},
			},
		},
		fleetPage: fp,
	}

	// Capital J should jump forward to the next instance.
	fp.cursor = 1
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'J'}})
	if fp.cursor != 3 {
		t.Fatalf("J: cursor = %d, want 3", fp.cursor)
	}

	// Capital K should jump backward to the previous instance.
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'K'}})
	if fp.cursor != 1 {
		t.Fatalf("K: cursor = %d, want 1", fp.cursor)
	}

	// shift+down should behave the same as J.
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyShiftDown})
	if fp.cursor != 3 {
		t.Fatalf("shift+down: cursor = %d, want 3", fp.cursor)
	}

	// shift+up should behave the same as K.
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyShiftUp})
	if fp.cursor != 1 {
		t.Fatalf("shift+up: cursor = %d, want 1", fp.cursor)
	}
}

// TestMigrateRenamedSessionGroupedReKeysAndPreventsDuplicate covers the #100
// fix: renaming a grouped session changes its group ID, so the saved layout,
// active group, open split, and last-active must all move to the new ID.
// Otherwise the stale ID lingers and buildRows renders it as a duplicate row
// alongside the live renamed group.
func TestMigrateRenamedSessionGroupedReKeysAndPreventsDuplicate(t *testing.T) {
	prevSet, prevDel := setGroupLayoutRemote, deleteGroupLayoutRemote
	setGroupLayoutRemote = func(state.GroupLayout) error { return nil }
	deleteGroupLayoutRemote = func(string, string, string) error { return nil }
	defer func() { setGroupLayoutRemote, deleteGroupLayoutRemote = prevSet, prevDel }()

	ref := InstanceRef{Fleet: "repo", Instance: "alpha"}
	inst := &fleet.Instance{Name: "alpha", Status: fleet.StatusRunning, ContainerID: "abc"}

	fp := newFleetPage()
	oldKey := computeGroupKey("repo", "alpha", "abc123")
	fp.savedGroups[oldKey] = savedGroup{
		GroupID:      "abc123",
		FleetName:    "repo",
		InstanceName: "alpha",
		Sessions:     []string{"alpha~abc123", "alpha~abc123~ff00"},
		PaneCount:    2,
	}
	fp.split.activeGroup = ActiveGroup{Ref: ref, GroupID: "abc123"}
	fp.split.ref = ref
	fp.split.session = "alpha~abc123"

	store := NewSessionStore()
	store.SetExpanded(ref, true)
	// Live discovery already reflects the rename: sessions carry the new ID.
	store.SetDiscovery(ref, []tmuxSession{{Name: "alpha~test"}, {Name: "alpha~test~ff00"}})
	store.SetLastActive(ref, lastSession{sessionName: "alpha~abc123", groupID: "abc123"})

	m := &model{
		st: &state.State{
			Fleets:       map[string]*fleet.Fleet{"repo": {Name: "repo", Instances: []*fleet.Instance{inst}}},
			GroupLayouts: map[string]state.GroupLayout{oldKey: {GroupID: "abc123", FleetName: "repo", InstanceName: "alpha", Sessions: []string{"alpha~abc123"}}},
		},
		fleetPage:    fp,
		sessionStore: store,
	}

	m.migrateRenamedSession(sessionRenamedMsg{
		ref:        ref,
		oldName:    "alpha~abc123",
		newName:    "alpha~test",
		oldGroupID: "abc123",
		newGroupID: "test",
	})

	newKey := computeGroupKey("repo", "alpha", "test")
	if _, ok := fp.savedGroups[oldKey]; ok {
		t.Fatal("saved group still keyed under old group ID after rename")
	}
	sg, ok := fp.savedGroups[newKey]
	if !ok {
		t.Fatal("saved group not re-keyed to new group ID")
	}
	if sg.GroupID != "test" {
		t.Fatalf("saved group GroupID = %q, want test", sg.GroupID)
	}
	if !slices.Equal(sg.Sessions, []string{"alpha~test", "alpha~test~ff00"}) {
		t.Fatalf("saved group Sessions = %#v, want reprefixed names", sg.Sessions)
	}
	if _, ok := m.st.GroupLayouts[oldKey]; ok {
		t.Fatal("state group layout still keyed under old group ID")
	}
	if _, ok := m.st.GroupLayouts[newKey]; !ok {
		t.Fatal("state group layout not re-keyed to new group ID")
	}
	if fp.split.activeGroup.GroupID != "test" {
		t.Fatalf("activeGroup.GroupID = %q, want test", fp.split.activeGroup.GroupID)
	}
	if fp.split.session != "alpha~test" {
		t.Fatalf("splitSession = %q, want alpha~test", fp.split.session)
	}
	if last, ok := store.LastActive(ref); !ok || last.groupID != "test" || last.sessionName != "alpha~test" {
		t.Fatalf("lastActive = %#v, want {alpha~test test}", last)
	}

	// After migration the saved group is live, so prune keeps it and buildRows
	// renders exactly one session row for the instance — no duplicate.
	m.pruneSavedGroupsForInstance(ref)
	fp.buildRows(m)
	sessionRows := 0
	for _, r := range fp.rows {
		if r.kind == rowSession {
			sessionRows++
		}
	}
	if sessionRows != 1 {
		t.Fatalf("got %d session rows after rename, want 1 (duplicate not prevented)", sessionRows)
	}
}

// TestMigrateRenamedSessionUngroupedFollowsNewName covers the ungrouped path:
// the pseudo group ID equals the session name, so the split and last-active
// references must track the new name so the shell isn't stranded.
func TestMigrateRenamedSessionUngroupedFollowsNewName(t *testing.T) {
	ref := InstanceRef{Fleet: "repo", Instance: "alpha"}
	fp := newFleetPage()
	fp.split.activeGroup = ActiveGroup{Ref: ref, GroupID: "foo"}
	fp.split.ref = ref
	fp.split.session = "foo"

	store := NewSessionStore()
	store.SetExpanded(ref, true)
	store.SetLastActive(ref, lastSession{sessionName: "foo", groupID: "foo"})

	m := &model{
		st:           &state.State{Fleets: map[string]*fleet.Fleet{}},
		fleetPage:    fp,
		sessionStore: store,
	}

	m.migrateRenamedSession(sessionRenamedMsg{ref: ref, oldName: "foo", newName: "bar"})

	if fp.split.session != "bar" {
		t.Fatalf("splitSession = %q, want bar", fp.split.session)
	}
	if fp.split.activeGroup.GroupID != "bar" {
		t.Fatalf("activeGroup.GroupID = %q, want bar", fp.split.activeGroup.GroupID)
	}
	if last, ok := store.LastActive(ref); !ok || last.sessionName != "bar" || last.groupID != "bar" {
		t.Fatalf("lastActive = %#v, want {bar bar}", last)
	}
}

// TestPruneWithStaleRuntimeDeletesMigratedGroup demonstrates the race condition
// that the sessionRenamedMsg handler avoids by skipping prune. When the runtime
// cache still has OLD session names (stale), pruneSavedGroupsForInstance treats
// the newly re-keyed group as not-live and deletes it.
func TestPruneWithStaleRuntimeDeletesMigratedGroup(t *testing.T) {
	prevSet, prevDel := setGroupLayoutRemote, deleteGroupLayoutRemote
	setGroupLayoutRemote = func(state.GroupLayout) error { return nil }
	deleteGroupLayoutRemote = func(string, string, string) error { return nil }
	defer func() { setGroupLayoutRemote, deleteGroupLayoutRemote = prevSet, prevDel }()

	ref := InstanceRef{Fleet: "repo", Instance: "alpha"}
	inst := &fleet.Instance{Name: "alpha", Status: fleet.StatusRunning, ContainerID: "abc"}

	fp := newFleetPage()
	oldKey := computeGroupKey("repo", "alpha", "abc123")
	fp.savedGroups[oldKey] = savedGroup{
		GroupID:      "abc123",
		FleetName:    "repo",
		InstanceName: "alpha",
		Sessions:     []string{"alpha~abc123", "alpha~abc123~ff00"},
		PaneCount:    2,
	}
	fp.split.activeGroup = ActiveGroup{Ref: ref, GroupID: "abc123"}
	fp.split.ref = ref
	fp.split.session = "alpha~abc123"

	store := NewSessionStore()
	store.SetExpanded(ref, true)
	// Stale discovery: still has the OLD session names.
	store.SetDiscovery(ref, []tmuxSession{{Name: "alpha~abc123"}, {Name: "alpha~abc123~ff00"}})
	store.SetLastActive(ref, lastSession{sessionName: "alpha~abc123", groupID: "abc123"})

	m := &model{
		st: &state.State{
			Fleets:       map[string]*fleet.Fleet{"repo": {Name: "repo", Instances: []*fleet.Instance{inst}}},
			GroupLayouts: map[string]state.GroupLayout{oldKey: {GroupID: "abc123", FleetName: "repo", InstanceName: "alpha", Sessions: []string{"alpha~abc123"}}},
		},
		fleetPage:    fp,
		sessionStore: store,
	}

	// Step 1: Migrate re-keys everything from oldGroupID to newGroupID.
	m.migrateRenamedSession(sessionRenamedMsg{
		ref:        ref,
		oldName:    "alpha~abc123",
		newName:    "alpha~test",
		oldGroupID: "abc123",
		newGroupID: "test",
	})

	newKey := computeGroupKey("repo", "alpha", "test")
	if _, ok := fp.savedGroups[newKey]; !ok {
		t.Fatal("precondition: saved group should exist under new key after migrate")
	}

	// Step 2: Prune with stale discovery — "test" is NOT in the live set
	// because discovery still only has "abc123" sessions. This deletes the
	// migrated group, which is exactly the bug the handler fix prevents.
	m.pruneSavedGroupsForInstance(ref)

	if _, ok := fp.savedGroups[newKey]; ok {
		t.Fatal("expected prune with stale discovery to delete the migrated group (demonstrates the race)")
	}

	// This confirms that calling prune with stale data is destructive.
	// The fix in sessionRenamedMsg handler skips prune entirely, letting the
	// next periodic runtime refresh (with fresh data) handle pruning safely.
}

// navigateToCacheRow expands the Caching section and moves the cursor onto the
// given cache row (buildkit/deb/image), starting from a freshly opened dialog.
func navigateToCacheRow(t *testing.T, fp *fleetPage, m *model, row int) {
	t.Helper()
	guard := 0
	for fp.dlg.row != editFleetRowCaching {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatal("never reached Caching header")
		}
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand
	guard = 0
	for fp.dlg.row != row {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatalf("never reached cache row %d", row)
		}
	}
}

// TestEditFleetSavesDebAndImageCache verifies the two new cache toggles persist
// instantly through the shared Caching interaction model.
func TestEditFleetSavesDebAndImageCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha"}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToCacheRow(t, fp, m, editFleetRowDebCache)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !fp.editFleet.debCache || !f.Settings.DebCacheServer {
		t.Fatalf("deb cache toggle did not persist: dialog=%v saved=%v", fp.editFleet.debCache, f.Settings.DebCacheServer)
	}

	navigateToCacheRow(t, fp, m, editFleetRowImageCache)
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeySpace})
	if !fp.editFleet.imageCache || !f.Settings.ImageCacheServer {
		t.Fatalf("image cache toggle did not persist: dialog=%v saved=%v", fp.editFleet.imageCache, f.Settings.ImageCacheServer)
	}
}

// navigateToCustomMountRow expands the Custom mounts section and moves the
// cursor onto the idx-th existing mount row, from a freshly opened dialog.
func navigateToCustomMountRow(t *testing.T, fp *fleetPage, m *model, idx int) {
	t.Helper()
	guard := 0
	for fp.dlg.row != editFleetRowCustomMounts {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatal("never reached Custom mounts header")
		}
	}
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}) // expand
	want := editFleetRowCustomMountBase + idx
	guard = 0
	for fp.dlg.row != want {
		fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
		if guard++; guard > 20 {
			t.Fatalf("never reached custom-mount row %d", idx)
		}
	}
}

// TestEditFleetRemoveMountRequiresConfirm verifies the custom-mount [remove]
// affordance is a two-step confirm (mirroring the Caching [Delete cache] flow):
// the first Enter arms the confirm without removing, and the second Enter
// performs the removal (instant-save).
func TestEditFleetRemoveMountRequiresConfirm(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{CustomMounts: []string{"/opt/data"}}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToCustomMountRow(t, fp, m, 0)

	// First Enter only arms the confirm — the mount must still be present.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.editFleet.mountRemoveConfirm {
		t.Fatal("first Enter should arm the remove confirm")
	}
	if len(fp.editFleet.customMounts) != 1 || len(f.Settings.CustomMounts) != 1 {
		t.Fatalf("mount removed before confirm: dialog=%v saved=%v", fp.editFleet.customMounts, f.Settings.CustomMounts)
	}

	// Second Enter performs the removal and disarms.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if fp.editFleet.mountRemoveConfirm {
		t.Fatal("confirm should disarm after removal")
	}
	if len(fp.editFleet.customMounts) != 0 || len(f.Settings.CustomMounts) != 0 {
		t.Fatalf("mount not removed after confirm: dialog=%v saved=%v", fp.editFleet.customMounts, f.Settings.CustomMounts)
	}
}

// TestEditFleetRemoveMountConfirmCancels verifies that Esc cancels an armed
// remove confirm without removing the mount or closing the dialog, and that
// moving the cursor off the row also disarms it.
func TestEditFleetRemoveMountConfirmCancels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubFleetSettingsSave(t)

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{CustomMounts: []string{"/opt/data", "/srv/cache"}}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp}

	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToCustomMountRow(t, fp, m, 0)

	// Arm, then Esc cancels the confirm but keeps the dialog open and the mount.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.editFleet.mountRemoveConfirm {
		t.Fatal("Esc should cancel the armed confirm")
	}
	if fp.mode != viewEditFleet {
		t.Fatal("Esc on an armed confirm must not close the dialog")
	}
	if len(fp.editFleet.customMounts) != 2 {
		t.Fatalf("Esc removed a mount: %v", fp.editFleet.customMounts)
	}

	// Arm again, then a row move disarms it.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyDown})
	if fp.editFleet.mountRemoveConfirm {
		t.Fatal("moving the cursor should disarm the confirm")
	}
	if len(fp.editFleet.customMounts) != 2 {
		t.Fatalf("row move removed a mount: %v", fp.editFleet.customMounts)
	}
}

// TestDeleteCacheCmdDispatchesByKind verifies deleteCacheCmd calls the matching
// per-cache delete RPC for each kind.
func TestDeleteCacheCmdDispatchesByKind(t *testing.T) {
	var bk, deb, img string
	origBK, origDeb, origImg := deleteBuildkitCacheRemote, deleteDebCacheRemote, deleteImageCacheRemote
	deleteBuildkitCacheRemote = func(f string) error { bk = f; return nil }
	deleteDebCacheRemote = func(f string) error { deb = f; return nil }
	deleteImageCacheRemote = func(f string) error { img = f; return nil }
	t.Cleanup(func() {
		deleteBuildkitCacheRemote, deleteDebCacheRemote, deleteImageCacheRemote = origBK, origDeb, origImg
	})

	cases := []struct {
		kind cacheKind
		got  *string
	}{
		{cacheBuildkit, &bk}, {cacheDeb, &deb}, {cacheImage, &img},
	}
	for _, c := range cases {
		msg, ok := deleteCacheCmd(c.kind, "alpha")().(deleteCacheDoneMsg)
		if !ok {
			t.Fatalf("kind %d: cmd did not return deleteCacheDoneMsg", c.kind)
		}
		if msg.kind != c.kind || msg.err != nil {
			t.Fatalf("kind %d: msg = %+v", c.kind, msg)
		}
		if *c.got != "alpha" {
			t.Fatalf("kind %d: matching RPC not called (got %q)", c.kind, *c.got)
		}
	}
}

// TestEditFleetMountHostFolder: [f] on a custom mount opens its host-folder
// input; Enter saves the folder (cleaned) to the fleet's settings and the
// row and footer show it; a relative one keeps the input open with the
// error; an empty one goes back to the .mnt folder; removing the mount drops
// its folder; a save the daemon refuses is reverted, its reason shown.
func TestEditFleetMountHostFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var saved fleet.FleetSettings
	fail := error(nil)
	orig := setFleetSettingsRemote
	setFleetSettingsRemote = func(_ string, s fleet.FleetSettings, _ *fleet.FleetSettings) ([]string, error) {
		if fail != nil {
			return nil, fail
		}
		saved = s
		return nil, nil
	}
	t.Cleanup(func() { setFleetSettingsRemote = orig })

	f := &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{CustomMounts: []string{"/opt/data", "/srv"}}}
	fp := newFleetPage()
	fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	m := &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": f}}, fleetPage: fp, width: 120, height: 50}
	fp.updateNormal(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToCustomMountRow(t, fp, m, 0)
	if hint := fp.editFleetHint(); !strings.Contains(hint, "[f] Host folder") {
		t.Errorf("hint %q does not offer the host folder", hint)
	}
	typeIn := func(s string) {
		for _, r := range s {
			fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}

	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if !fp.editFleet.editingMountHost {
		t.Fatal("[f] did not open the host-folder input")
	}
	typeIn("data")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !fp.editFleet.editingMountHost || !strings.Contains(fp.customMountFooter(""), "absolute") {
		t.Fatalf("a relative folder: editing %v, footer %q", fp.editFleet.editingMountHost, fp.customMountFooter(""))
	}
	fp.mountHostInput.SetValue("/data/big/")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if fp.editFleet.editingMountHost || saved.CustomMountHostFolders["/opt/data"] != "/data/big" {
		t.Fatalf("saved %+v (editing %v)", saved.CustomMountHostFolders, fp.editFleet.editingMountHost)
	}
	if footer := fp.customMountFooter(""); !strings.Contains(footer, "host: /data/big") {
		t.Errorf("footer %q does not name the host folder", footer)
	}
	if view := fp.renderEditFleet(m); !strings.Contains(view, "→ /data/big") {
		t.Errorf("the row does not show its host folder:\n%s", view)
	}

	// The daemon refuses one (fleet's own state): reverted, reason shown.
	fail = errors.New("invalid custom mount: overlaps fleet's own state")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	fp.mountHostInput.SetValue("/home/u/.fleet")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if fp.editFleet.customMountHosts["/opt/data"] != "/data/big" || !strings.Contains(fp.customMountFooter(""), "fleet's own state") {
		t.Errorf("a refused save: hosts %v, footer %q", fp.editFleet.customMountHosts, fp.customMountFooter(""))
	}
	fail = nil
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEsc})
	if fp.editFleet.editingMountHost || fp.mode != viewEditFleet {
		t.Fatal("esc should leave the input, not the dialog")
	}

	// Empty: back to the .mnt folder.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	fp.mountHostInput.SetValue("")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(saved.CustomMountHostFolders) != 0 || !strings.Contains(fp.customMountFooter(""), ".mnt") {
		t.Errorf("cleared: saved %v, footer %q", saved.CustomMountHostFolders, fp.customMountFooter(""))
	}

	// Removing a mount takes its folder with it.
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	fp.mountHostInput.SetValue("/data/big")
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	fp.updateEditFleet(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(saved.CustomMounts) != 1 || len(saved.CustomMountHostFolders) != 0 {
		t.Errorf("after remove: %+v", saved)
	}
}

// addMountFixture is fleet alpha's dialog (one custom mount, /srv, bound to
// /data/srv) open on its "+ Add mount" row. Every settings save is counted in
// attempts and, unless fail refuses it as the daemon would, kept in saves.
type addMountFixture struct {
	fp       *fleetPage
	m        *model
	f        *fleet.Fleet
	attempts int
	saves    []fleet.FleetSettings
	fail     error
}

func newAddMountFixture(t *testing.T) *addMountFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fx := &addMountFixture{}
	orig := setFleetSettingsRemote
	setFleetSettingsRemote = func(_ string, s fleet.FleetSettings, _ *fleet.FleetSettings) ([]string, error) {
		fx.attempts++
		if fx.fail != nil {
			return nil, fx.fail
		}
		fx.saves = append(fx.saves, s)
		return nil, nil
	}
	t.Cleanup(func() { setFleetSettingsRemote = orig })

	fx.f = &fleet.Fleet{Name: "alpha", Settings: fleet.FleetSettings{
		CustomMounts:           []string{"/srv"},
		CustomMountHostFolders: map[string]string{"/srv": "/data/srv"},
	}}
	fx.fp = newFleetPage()
	fx.fp.rows = []row{{kind: rowFleetHeader, fleetName: "alpha"}}
	fx.m = &model{st: &state.State{Fleets: map[string]*fleet.Fleet{"alpha": fx.f}}, fleetPage: fx.fp, width: 120, height: 50}
	fx.fp.updateNormal(fx.m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	navigateToCustomMountRow(t, fx.fp, fx.m, 1) // the add row, past /srv
	return fx
}

func (fx *addMountFixture) press(keys ...tea.KeyType) {
	for _, k := range keys {
		fx.fp.updateEditFleet(fx.m, tea.KeyMsg{Type: k})
	}
}

func (fx *addMountFixture) typeIn(s string) {
	for _, r := range s {
		fx.fp.updateEditFleet(fx.m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// unchanged reports whether the dialog's working copy and the fleet's settings
// still hold only the fixture's /srv mount and its folder.
func (fx *addMountFixture) unchanged() bool {
	srv := map[string]string{"/srv": "/data/srv"}
	return slices.Equal(fx.fp.editFleet.customMounts, []string{"/srv"}) && maps.Equal(fx.fp.editFleet.customMountHosts, srv) &&
		slices.Equal(fx.f.Settings.CustomMounts, []string{"/srv"}) && maps.Equal(fx.f.Settings.CustomMountHostFolders, srv)
}

// TestEditFleetAddMountDefaultHost: "+ Add mount" takes the in-instance path
// first, refusing a relative or repeated one, then offers the optional host
// folder without saving anything; an empty one saves the mount once with its
// .mnt folder, the other mount's folder kept.
func TestEditFleetAddMountDefaultHost(t *testing.T) {
	fx := newAddMountFixture(t)
	fx.press(tea.KeyEnter)
	if !fx.fp.editFleet.addingMount || !strings.Contains(fx.fp.editFleetHint(), "[enter] Next") {
		t.Fatalf("enter on the add row: adding %v, hint %q", fx.fp.editFleet.addingMount, fx.fp.editFleetHint())
	}
	if footer := fx.fp.customMountFooter(""); !strings.Contains(footer, "inside the instance") {
		t.Errorf("the path step's footer %q does not say the path is the instance's", footer)
	}

	fx.typeIn("opt/data")
	fx.press(tea.KeyEnter)
	if fx.fp.editFleet.addingMountHost || !strings.Contains(fx.fp.customMountFooter(""), "absolute") {
		t.Fatalf("a relative path: host step %v, footer %q", fx.fp.editFleet.addingMountHost, fx.fp.customMountFooter(""))
	}
	fx.fp.customMountInput.SetValue("/srv/")
	fx.press(tea.KeyEnter)
	if fx.fp.editFleet.addingMountHost || !strings.Contains(fx.fp.customMountFooter(""), "/srv is already mounted") {
		t.Fatalf("a repeated path: host step %v, footer %q", fx.fp.editFleet.addingMountHost, fx.fp.customMountFooter(""))
	}

	fx.fp.customMountInput.SetValue("/opt/data/")
	fx.press(tea.KeyEnter)
	if !fx.fp.editFleet.addingMountHost || fx.fp.editFleet.newMountPath != "/opt/data" {
		t.Fatalf("a valid path: host step %v, held path %q", fx.fp.editFleet.addingMountHost, fx.fp.editFleet.newMountPath)
	}
	if fx.attempts != 0 || !fx.unchanged() {
		t.Fatalf("saved before the host step was accepted: %d saves, mounts %v", fx.attempts, fx.fp.editFleet.customMounts)
	}
	view := fx.fp.renderEditFleet(fx.m)
	for _, want := range []string{"New mount: /opt/data", "Host folder (optional):", "[enter] Add mount  [esc] Back"} {
		if !strings.Contains(view, want) {
			t.Errorf("the host step does not show %q:\n%s", want, view)
		}
	}
	footer := fx.fp.customMountFooter("")
	for _, want := range []string{"Optional", "~/.fleet/workspaces/alpha/.mnt/opt/data", "daemon host", "(this computer)"} {
		if !strings.Contains(footer, want) {
			t.Errorf("the host step's footer does not say %q:\n%s", want, footer)
		}
	}
	t.Setenv(fleetclient.EnvServer, "fleetd.example:7777")
	if footer := fx.fp.customMountFooter(""); !strings.Contains(footer, "(not this computer)") {
		t.Errorf("a remote TUI's footer does not say the folder is not this computer's:\n%s", footer)
	}

	fx.press(tea.KeyEnter)
	if fx.attempts != 1 || len(fx.saves) != 1 {
		t.Fatalf("the default host folder: %d saves, want 1", fx.attempts)
	}
	saved := fx.saves[0]
	if !slices.Equal(saved.CustomMounts, []string{"/srv", "/opt/data"}) || !maps.Equal(saved.CustomMountHostFolders, map[string]string{"/srv": "/data/srv"}) {
		t.Errorf("saved %v with folders %v", saved.CustomMounts, saved.CustomMountHostFolders)
	}
	if fx.fp.editFleet.addingMount || fx.fp.editFleet.addingMountHost || fx.fp.dlg.row != fx.fp.customMountAddRow() {
		t.Errorf("after the save: adding %v/%v, row %d (add row %d)", fx.fp.editFleet.addingMount, fx.fp.editFleet.addingMountHost, fx.fp.dlg.row, fx.fp.customMountAddRow())
	}
}

// TestEditFleetAddMountCustomHost: a typed host folder is checked in its step
// (a relative one keeps the step, the held path and the error) and saved
// cleaned with the mount in one save; the row shows it and [f] opens on it.
func TestEditFleetAddMountCustomHost(t *testing.T) {
	fx := newAddMountFixture(t)
	fx.press(tea.KeyEnter)
	fx.typeIn("/cache")
	fx.press(tea.KeyEnter)
	fx.typeIn("bulk/cache")
	if footer := fx.fp.customMountFooter(""); !strings.Contains(footer, "daemon host") || !strings.Contains(footer, "does not create it") {
		t.Errorf("a typed folder's footer:\n%s", footer)
	}
	fx.press(tea.KeyEnter)
	if !fx.fp.editFleet.addingMountHost || fx.fp.editFleet.newMountPath != "/cache" || !strings.Contains(fx.fp.customMountFooter(""), "absolute") {
		t.Fatalf("a relative folder: host step %v, held path %q, footer %q", fx.fp.editFleet.addingMountHost, fx.fp.editFleet.newMountPath, fx.fp.customMountFooter(""))
	}
	if fx.attempts != 0 || !fx.unchanged() {
		t.Fatalf("a relative folder was saved: %d saves", fx.attempts)
	}
	fx.typeIn("x")
	if fx.fp.editFleet.mountHostErr != "" {
		t.Errorf("typing kept the stale error %q", fx.fp.editFleet.mountHostErr)
	}

	fx.fp.mountHostInput.SetValue(" /mnt/bulk//cache/ ")
	fx.press(tea.KeyEnter)
	if fx.attempts != 1 || len(fx.saves) != 1 {
		t.Fatalf("a custom host folder: %d saves, want 1", fx.attempts)
	}
	want := map[string]string{"/srv": "/data/srv", "/cache": "/mnt/bulk/cache"}
	if saved := fx.saves[0]; !slices.Equal(saved.CustomMounts, []string{"/srv", "/cache"}) || !maps.Equal(saved.CustomMountHostFolders, want) {
		t.Errorf("saved %v with folders %v", saved.CustomMounts, saved.CustomMountHostFolders)
	}
	if view := fx.fp.renderEditFleet(fx.m); !strings.Contains(view, "/cache → /mnt/bulk/cache") {
		t.Errorf("the new row does not show its host folder:\n%s", view)
	}

	fx.press(tea.KeyUp)
	if footer := fx.fp.customMountFooter(""); !strings.Contains(footer, "host: /mnt/bulk/cache") {
		t.Errorf("the new mount's footer %q", footer)
	}
	fx.typeIn("f")
	if !fx.fp.editFleet.editingMountHost || fx.fp.mountHostInput.Value() != "/mnt/bulk/cache" {
		t.Errorf("[f] on the new mount: editing %v, value %q", fx.fp.editFleet.editingMountHost, fx.fp.mountHostInput.Value())
	}
	fx.press(tea.KeyEsc)
	if fx.attempts != 1 {
		t.Errorf("[f] then esc saved: %d saves", fx.attempts)
	}
}

// TestEditFleetAddMountBackAndCancel: Esc in the host-folder step goes back to
// the path with both drafts kept; Esc there cancels the add with nothing
// saved, the dialog open on the add row, and the next add starts blank;
// ctrl+c in the step closes the dialog, saving nothing.
func TestEditFleetAddMountBackAndCancel(t *testing.T) {
	fx := newAddMountFixture(t)
	fx.press(tea.KeyEnter)
	fx.typeIn("/opt/data")
	fx.press(tea.KeyEnter)
	fx.typeIn("/mnt/bulk")

	fx.press(tea.KeyEsc)
	if fx.fp.editFleet.addingMountHost || !fx.fp.editFleet.addingMount || fx.fp.customMountInput.Value() != "/opt/data" {
		t.Fatalf("esc in the host step: host step %v, adding %v, path %q", fx.fp.editFleet.addingMountHost, fx.fp.editFleet.addingMount, fx.fp.customMountInput.Value())
	}
	if fx.fp.mode != viewEditFleet || !strings.Contains(fx.fp.editFleetHint(), "[esc] Cancel") {
		t.Fatalf("esc in the host step left mode %v, hint %q", fx.fp.mode, fx.fp.editFleetHint())
	}
	fx.press(tea.KeyEnter)
	if !fx.fp.editFleet.addingMountHost || fx.fp.mountHostInput.Value() != "/mnt/bulk" {
		t.Fatalf("back in the host step: %v, folder %q", fx.fp.editFleet.addingMountHost, fx.fp.mountHostInput.Value())
	}

	fx.press(tea.KeyEsc, tea.KeyEsc)
	if fx.fp.editFleet.addingMount || fx.fp.mode != viewEditFleet || fx.fp.dlg.row != fx.fp.customMountAddRow() {
		t.Fatalf("esc twice: adding %v, mode %v, row %d", fx.fp.editFleet.addingMount, fx.fp.mode, fx.fp.dlg.row)
	}
	if fx.attempts != 0 || !fx.unchanged() {
		t.Fatalf("a cancelled add saved: %d saves, mounts %v", fx.attempts, fx.fp.editFleet.customMounts)
	}
	if view := fx.fp.renderEditFleet(fx.m); strings.Contains(view, "/opt/data") || !strings.Contains(view, "+ Add mount") {
		t.Errorf("a cancelled add still shows:\n%s", view)
	}

	fx.press(tea.KeyEnter)
	if fx.fp.customMountInput.Value() != "" {
		t.Errorf("the next add starts with %q", fx.fp.customMountInput.Value())
	}
	fx.typeIn("/opt/data")
	fx.press(tea.KeyEnter)
	if fx.fp.mountHostInput.Value() != "" {
		t.Errorf("the next host step starts with %q", fx.fp.mountHostInput.Value())
	}
	fx.typeIn("/mnt/bulk")
	fx.press(tea.KeyCtrlC)
	if fx.fp.mode != viewNormal || fx.attempts != 0 || !fx.unchanged() {
		t.Fatalf("ctrl+c in the host step: mode %v, %d saves", fx.fp.mode, fx.attempts)
	}
	fx.fp.updateNormal(fx.m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if fx.fp.editFleet.addingMount || fx.fp.editFleet.addingMountHost || fx.fp.editFleet.newMountPath != "" {
		t.Errorf("the reopened dialog is still adding: %+v", fx.fp.editFleet)
	}
}

// TestEditFleetAddMountSaveFailure: a save the daemon refuses leaves the
// mounts, their folders and the fleet's settings as they were, keeps the step
// open with the reason, the held path and the typed folder, and a retry saves.
func TestEditFleetAddMountSaveFailure(t *testing.T) {
	fx := newAddMountFixture(t)
	fx.fail = errors.New("invalid custom mount: overlaps fleet's own state")
	fx.press(tea.KeyEnter)
	fx.typeIn("/opt/data")
	fx.press(tea.KeyEnter)
	fx.typeIn("/home/u/.fleet")
	fx.press(tea.KeyEnter)
	if fx.attempts != 1 || len(fx.saves) != 0 || !fx.unchanged() {
		t.Fatalf("a refused save: %d attempts, %d saves, mounts %v, folders %v", fx.attempts, len(fx.saves), fx.fp.editFleet.customMounts, fx.fp.editFleet.customMountHosts)
	}
	if !fx.fp.editFleet.addingMountHost || fx.fp.editFleet.newMountPath != "/opt/data" || fx.fp.mountHostInput.Value() != "/home/u/.fleet" {
		t.Fatalf("a refused save left the step: %v, path %q, folder %q", fx.fp.editFleet.addingMountHost, fx.fp.editFleet.newMountPath, fx.fp.mountHostInput.Value())
	}
	footer := fx.fp.customMountFooter("")
	if !strings.Contains(footer, "not saved") || !strings.Contains(footer, "fleet's own state") {
		t.Errorf("a refused save's footer %q", footer)
	}
	// The long reason wraps inside the footer's column: indented, within the
	// dialog's 46.
	for _, line := range strings.Split("  "+footer, "\n") {
		if w := ansi.StringWidth(line); w > 46 || !strings.HasPrefix(ansi.Strip(line), "  ") {
			t.Errorf("footer line %q is %d wide or not indented", ansi.Strip(line), w)
		}
	}

	fx.fail = nil
	fx.fp.mountHostInput.SetValue("/mnt/ok")
	fx.press(tea.KeyEnter)
	if fx.attempts != 2 || len(fx.saves) != 1 {
		t.Fatalf("the retry: %d attempts, %d saves", fx.attempts, len(fx.saves))
	}
	if saved := fx.saves[0]; !slices.Equal(saved.CustomMounts, []string{"/srv", "/opt/data"}) || saved.CustomMountHostFolders["/opt/data"] != "/mnt/ok" {
		t.Errorf("the retry saved %v with folders %v", saved.CustomMounts, saved.CustomMountHostFolders)
	}
}
