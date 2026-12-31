package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func openAcceleratorDialog(t *testing.T, selection string, reply *fleetgrpc.ListAcceleratorsReply) (*model, *fleetPage, *fleet.Fleet) {
	t.Helper()
	stubFleetSettingsSave(t)
	orig := listAcceleratorsRemote
	listAcceleratorsRemote = func() (*fleetgrpc.ListAcceleratorsReply, error) { return reply, nil }
	t.Cleanup(func() { listAcceleratorsRemote = orig })

	m, p := newFocusModel()
	f := m.st.Fleets["alpha"]
	f.Settings.Accelerator = selection
	cmd := p.openEditFleetDialog(m)
	if cmd == nil {
		t.Fatal("opening settings should start a device probe")
	}
	p.Update(m, cmd())
	rows := p.visibleEditFleetRows()
	i := slices.Index(rows, editFleetRowAccelerator)
	if i < 1 || rows[i-1] != editFleetRowMemoryLimit {
		t.Fatal("accelerator should follow the memory limit")
	}
	for range i {
		p.Update(m, key('j'))
	}
	if p.dlg.row != editFleetRowAccelerator {
		t.Fatal("accelerator setting is not navigable")
	}
	return m, p, f
}

func TestFleetAcceleratorToggleCycleAndSave(t *testing.T) {
	devices := []*fleetgrpc.Accelerator{
		{Id: "renderD128", Name: "Intel Graphics"},
		{Id: "nvidia", Name: "NVIDIA GPU"},
	}
	m, p, f := openAcceleratorDialog(t, "", &fleetgrpc.ListAcceleratorsReply{Devices: devices})
	view := func() string { return ansi.Strip(p.renderEditFleetDialog(m)) }
	if v := view(); !strings.Contains(v, "Attach an accelerator [ Off ]") || !strings.Contains(v, "create or rebuild") {
		t.Fatalf("unexpected initial view:\n%s", v)
	}
	saves := 0
	setFleetSettingsRemote = func(name string, settings fleet.FleetSettings, _ *fleet.FleetSettings) ([]string, error) {
		saves++
		if name != f.Name || settings.Accelerator != f.Settings.Accelerator {
			t.Fatalf("saved %s/%s instead of %s/%s", name, settings.Accelerator, f.Name, f.Settings.Accelerator)
		}
		return nil, nil
	}
	for i, test := range []struct {
		key     tea.KeyMsg
		want    string
		display string
	}{
		{key(' '), "auto", "[ Auto ]"},
		{key('l'), "renderD128", "Intel Graphics"},
		{tea.KeyMsg{Type: tea.KeyRight}, "nvidia", "NVIDIA GPU"},
		{key('l'), "", "[ Off ]"},
		{tea.KeyMsg{Type: tea.KeyLeft}, "nvidia", "[ NVIDIA GPU ]"},
		{key('h'), "renderD128", "[ Intel Graphics ]"},
		{tea.KeyMsg{Type: tea.KeyEnter}, "", "[ Off ]"},
	} {
		p.Update(m, test.key)
		if saves != i+1 || f.Settings.Accelerator != test.want || !strings.Contains(view(), test.display) {
			t.Fatalf("step %d saved %q after %d writes, want %q:\n%s", i, f.Settings.Accelerator, saves, test.want, view())
		}
	}
}

func TestFleetAcceleratorShowsModelAndKeepsDeviceID(t *testing.T) {
	const name = "AMD Radeon RX 9070 XT · 16 GiB"
	m, p, f := openAcceleratorDialog(t, "renderD128", &fleetgrpc.ListAcceleratorsReply{
		Devices: []*fleetgrpc.Accelerator{{Id: "renderD128", Name: name}},
	})
	view := ansi.Strip(p.renderEditFleetDialog(m))
	if !strings.Contains(view, "[ Radeon RX 9070 XT ]") || !strings.Contains(view, name) || strings.Contains(view, "renderD128") {
		t.Fatalf("expected a short model in the row and full detail below:\n%s", view)
	}
	if f.Settings.Accelerator != "renderD128" {
		t.Fatal("rendering changed the saved device ID")
	}
}

func TestFleetAcceleratorRefreshAndHostWithoutGPU(t *testing.T) {
	m, p, f := openAcceleratorDialog(t, "renderD129", &fleetgrpc.ListAcceleratorsReply{UnavailableReason: "No device on Docker host"})
	if !strings.Contains(p.renderEditFleet(m), "not detected") {
		t.Fatal("stale GPU selection has no explanation")
	}
	// An unrelated save must never silently remove an absent device.
	p.Update(m, key('j'))
	p.Update(m, key(' '))
	if f.Settings.Accelerator != "renderD129" {
		t.Fatal("unrelated edit discarded saved device")
	}
	p.Update(m, key('k'))
	p.Update(m, key('l'))
	if f.Settings.Accelerator != "" || !strings.Contains(p.renderEditFleet(m), "No device on Docker host") {
		t.Fatal("missing host capability was not shown")
	}
	p.Update(m, key(' '))
	if f.Settings.Accelerator != "auto" || !strings.Contains(p.renderEditFleet(m), "Kubernetes GPU") {
		t.Fatal("Auto should still support a GPU-enabled cluster")
	}

	pending := p.Update(m, key('r'))
	listAcceleratorsRemote = func() (*fleetgrpc.ListAcceleratorsReply, error) {
		return nil, status.Error(codes.Unimplemented, "old")
	}
	fresh := p.Update(m, key('r'))
	p.Update(m, pending())
	if !strings.Contains(p.renderEditFleet(m), "Checking") {
		t.Fatal("a late device list overwrote a newer probe")
	}
	p.Update(m, fresh())
	p.Update(m, key(' '))
	if f.Settings.Accelerator != "auto" || !strings.Contains(m.message, "Update the Fleet daemon") {
		t.Fatal("an unsupported daemon accepted a change")
	}
}

func TestFleetAcceleratorSaveFailureReverts(t *testing.T) {
	m, p, f := openAcceleratorDialog(t, "auto", &fleetgrpc.ListAcceleratorsReply{})
	setFleetSettingsRemote = func(string, fleet.FleetSettings, *fleet.FleetSettings) ([]string, error) {
		return nil, errors.New("server unavailable")
	}
	p.Update(m, key(' '))
	if f.Settings.Accelerator != "auto" || !strings.Contains(p.renderEditFleet(m), "[ Auto ]") || !strings.Contains(m.message, "server unavailable") {
		t.Fatalf("failed save did not roll back: %q, %q", f.Settings.Accelerator, m.message)
	}
}

func TestFleetAcceleratorFollowsWatchWhileEditorIsOpen(t *testing.T) {
	m, p, f := openAcceleratorDialog(t, "auto", &fleetgrpc.ListAcceleratorsReply{})
	var saves []fleet.FleetSettings
	wantPrevious := ""
	setFleetSettingsRemote = func(_ string, settings fleet.FleetSettings, expected *fleet.FleetSettings) ([]string, error) {
		if expected == nil || expected.Accelerator != wantPrevious {
			t.Fatalf("wrong previous settings for save %d: %+v", len(saves), expected)
		}
		saves = append(saves, settings)
		return nil, nil
	}
	// A GUI on the same daemon turns GPU access off while the TUI editor
	// is still showing Auto. Save a different setting from this dialog.
	state := protoconv.StateToProto(m.st)
	state.Fleets[f.Name].Settings.Accelerator = ""
	updated, _ := m.Update(stateChangedMsg{state: state})
	*m = updated.(model)
	if !strings.Contains(p.renderEditFleet(m), "Attach an accelerator [ Off ]") {
		t.Fatal("the selector did not follow the watched accelerator")
	}
	p.Update(m, key('j'))
	p.Update(m, key(' '))
	if len(saves) != 1 || saves[0].Accelerator != "" || m.st.Fleets[f.Name].Settings.Accelerator != "" {
		t.Fatalf("an unrelated edit restored GPU access: %+v", saves)
	}

	// A later explicit GPU toggle uses the latest device choice, and
	// preserves changes to other settings made elsewhere.
	state = protoconv.StateToProto(m.st)
	wantPrevious = "renderD129"
	state.Fleets[f.Name].Settings.Accelerator = wantPrevious
	state.Fleets[f.Name].Settings.InstanceMemoryLimitGb = 8
	updated, _ = m.Update(stateChangedMsg{state: state})
	*m = updated.(model)
	p.Update(m, key('k'))
	p.Update(m, key(' '))
	if len(saves) != 2 || saves[1].Accelerator != "" || saves[1].InstanceMemoryLimitGB != 8 {
		t.Fatalf("GPU toggle did not use the latest fleet settings: %+v", saves)
	}
}

func TestFleetAcceleratorConflictBeforeWatchArrives(t *testing.T) {
	// The GUI has just turned GPU access off. The daemon knows already,
	// but the TUI still has the previous Auto value.
	serveFleetSettings(t, &settingsWarningServer{current: &fleetgrpc.FleetSettings{}})
	remote := setFleetSettingsRemote
	m, p, f := openAcceleratorDialog(t, "auto", &fleetgrpc.ListAcceleratorsReply{})
	setFleetSettingsRemote = remote
	for _, move := range []rune{'j', 'k'} { // unrelated setting, then GPU
		p.Update(m, key(move))
		m.message = ""
		p.Update(m, key(' '))
		if !strings.Contains(m.message, "Reopen Edit fleet") || strings.Contains(m.message, "rpc error") {
			t.Fatalf("no actionable conflict message on row %d: %q", p.dlg.row, m.message)
		}
		if f.Settings.PreferFleetLaunch != nil || f.Settings.Accelerator != "auto" {
			t.Fatal("save rejected by daemon was not rolled back")
		}
	}

	// Once Watch catches up, retry against the new settings.
	state := protoconv.StateToProto(m.st)
	state.Fleets[f.Name].Settings.Accelerator = ""
	updated, _ := m.Update(stateChangedMsg{state: state})
	*m = updated.(model)
	p.Update(m, key(' '))
	if m.message != "" || m.st.Fleets[f.Name].Settings.Accelerator != "auto" {
		t.Fatalf("retry against the refreshed settings failed: %q", m.message)
	}
}
