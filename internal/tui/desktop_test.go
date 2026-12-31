package tui

import (
	"context"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	desktopID1 = "01020304050607080901020304050607"
	desktopID2 = "11121314151617181911121314151617"
)

type desktopRPCStub struct {
	fleetgrpc.FleetServiceClient
	list    *fleetgrpc.ListDesktopEnvironmentsRequest
	catalog *fleetgrpc.ListDesktopEnvironmentsReply
	listErr error
	created []*fleetgrpc.CreateDesktopRequest
	streams []*desktopStreamStub
	rename  *fleetgrpc.RenameDesktopRequest
	stop    *fleetgrpc.StopDesktopRequest
}

type desktopStreamStub struct {
	fleetgrpc.FleetService_CreateDesktopClient
	ctx    context.Context
	events []*fleetgrpc.CreateDesktopEvent
}

func (s *desktopRPCStub) ListDesktopEnvironments(_ context.Context, req *fleetgrpc.ListDesktopEnvironmentsRequest, _ ...grpc.CallOption) (*fleetgrpc.ListDesktopEnvironmentsReply, error) {
	s.list = req
	return s.catalog, s.listErr
}

func (s *desktopRPCStub) CreateDesktop(ctx context.Context, req *fleetgrpc.CreateDesktopRequest, _ ...grpc.CallOption) (fleetgrpc.FleetService_CreateDesktopClient, error) {
	stream := s.streams[len(s.created)]
	s.created = append(s.created, req)
	stream.ctx = ctx
	return stream, nil
}

func (s *desktopStreamStub) Recv() (*fleetgrpc.CreateDesktopEvent, error) {
	if len(s.events) == 0 {
		return nil, io.EOF
	}
	ev := s.events[0]
	s.events = s.events[1:]
	return ev, nil
}

func (s *desktopRPCStub) RenameDesktop(_ context.Context, req *fleetgrpc.RenameDesktopRequest, _ ...grpc.CallOption) (*fleetgrpc.RenameDesktopReply, error) {
	s.rename = req
	return &fleetgrpc.RenameDesktopReply{}, nil
}

func (s *desktopRPCStub) StopDesktop(_ context.Context, req *fleetgrpc.StopDesktopRequest, _ ...grpc.CallOption) (*fleetgrpc.StopDesktopReply, error) {
	s.stop = req
	return &fleetgrpc.StopDesktopReply{}, nil
}

func desktopTestModel(t *testing.T) (*model, *fleetPage, *desktopRPCStub) {
	t.Helper()
	m := armadaTestModel(nil)
	f := &fleet.Fleet{Name: "alpha", Instances: []*fleet.Instance{{Name: "dev", Status: fleet.StatusRunning}}}
	f.Settings.LayoutPresets = []fleet.LayoutPreset{{Name: "template", PaneCommands: []string{"echo start"}}}
	m.st.Fleets = map[string]*fleet.Fleet{"alpha": f}
	m.sessionStore.SetExpanded(InstanceRef{Fleet: "alpha", Instance: "dev"}, true)
	p := m.fleetPage
	p.buildRows(m)
	p.cursor = 1
	stub := &desktopRPCStub{
		catalog: &fleetgrpc.ListDesktopEnvironmentsReply{Distro: "Debian", Environments: []*fleetgrpc.DesktopEnvironment{
			{Id: "gnome", Name: "GNOME", UnavailableReason: "Missing compositor"},
			{Id: "xfce", Name: "Xfce", Installed: true},
			{Id: "kde", Name: "KDE Plasma"},
		}},
	}
	orig := desktopClient
	desktopClient = func(context.Context, string) (fleetgrpc.FleetServiceClient, error) { return stub, nil }
	t.Cleanup(func() { desktopClient = orig })
	return m, p, stub
}

func TestDesktopDialogTypeAndEnvironment(t *testing.T) {
	m, p, svc := desktopTestModel(t)
	p.Update(m, key('a'))
	p.textInput.SetValue("test.1")
	tab := tea.KeyMsg{Type: tea.KeyTab}
	toggle := tea.KeyMsg{Type: tea.KeyCtrlT}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	p.Update(m, tab)
	view := func() string { return ansi.Strip(p.renderCreateSessionDialog(m)) }
	if v := view(); !strings.Contains(v, "[ Terminal ]") || !strings.Contains(v, "[ template ]") || !strings.Contains(v, "ctrl+t") || svc.list != nil {
		t.Fatalf("initial terminal dialog:\n%s", v)
	}

	load := p.Update(m, toggle)
	if p.Update(m, enter) != nil || !strings.Contains(view(), "Checking desktop") || strings.Contains(view(), "[enter] Create") {
		t.Fatalf("submitted before the check completed:\n%s", view())
	}
	p.Update(m, load())
	if svc.list.GetFleet() != "alpha" || svc.list.GetInstance() != "dev" {
		t.Fatalf("wrong probe: %v", svc.list)
	}
	if v := view(); !strings.Contains(v, "[ Desktop ]") || !strings.Contains(v, "[ Xfce ]") || !strings.Contains(v, "Installed · Debian") || strings.Contains(v, "Template:") {
		t.Fatalf("first available desktop:\n%s", v)
	}
	p.Update(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	if !strings.Contains(view(), "Missing compositor") || strings.Contains(view(), "[enter]") || p.Update(m, enter) != nil || p.mode != viewCreateSession {
		t.Fatalf("unavailable desktop submitted:\n%s", view())
	}
	p.Update(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	p.Update(m, toggle)
	if !strings.Contains(view(), "[ template ]") || p.textInput.Value() != "test.1" {
		t.Fatalf("lost name or template on switch:\n%s", view())
	}
	if p.Update(m, toggle) != nil || !strings.Contains(view(), "[ KDE Plasma ]") || !strings.Contains(view(), "Installs on first use") || !strings.Contains(view(), "[enter] Install and create") {
		t.Fatalf("lost environment selection:\n%s", view())
	}

	svc.streams = []*desktopStreamStub{{events: []*fleetgrpc.CreateDesktopEvent{
		{Step: "\x1b[31mInstalling KDE\x1b[0m"},
		{Ready: &fleetgrpc.DesktopSession{Id: desktopID1, Name: "test.1", Environment: "kde"}},
	}}}
	create := p.Update(m, enter)
	if p.mode != viewNormal || len(m.desktopStarts) != 1 {
		t.Fatal("launch should proceed in the background")
	}
	next := m.handleDesktopProgress(create().(desktopProgressMsg))
	if req := svc.created[0]; req.GetEnvironment() != "kde" || req.GetName() != "test.1" || req.GetFleet() != "alpha" || req.GetInstance() != "dev" {
		t.Fatalf("wrong desktop request: %v", req)
	}
	if m.desktopStarts[0].step != "Installing KDE" || !strings.Contains(p.View(m), "Installing KDE") {
		t.Fatalf("installer progress missing or unsanitized: %q", m.desktopStarts[0].step)
	}
	// Switching to settings does not interrupt the stream or drop the result.
	m.currentPage = newSettingsPage()
	updated, _ := m.Update(next())
	*m = updated.(model)
	m.currentPage = p
	if len(m.desktopStarts) != 0 || !strings.Contains(m.message, "test.1 is ready") || svc.streams[0].ctx.Err() == nil {
		t.Fatalf("stream did not finish: %q", m.message)
	}
	p.Update(m, key('a'))
	if !strings.Contains(view(), "[ Terminal ]") || !strings.Contains(view(), "[ none ]") {
		t.Fatalf("new dialog did not reset defaults:\n%s", view())
	}
}

func TestDesktopDialogPrefersInstalledThenInstallable(t *testing.T) {
	reply := &fleetgrpc.ListDesktopEnvironmentsReply{Environments: []*fleetgrpc.DesktopEnvironment{
		{Id: "gnome", Installed: true, UnavailableReason: "No compositor"},
		{Id: "xfce"},
		{Id: "kde", Installed: true},
	}}
	for _, want := range []string{"kde", "xfce", "gnome"} {
		options := &desktopOptions{}
		options.apply(reply, nil)
		if got := options.current().GetId(); got != want {
			t.Fatalf("selected %q, want %q", got, want)
		}
		reply.Environments = reply.Environments[:len(reply.Environments)-1]
	}
}

func TestDesktopDialogRejectsKnownDuplicatesAndRevealsNewDesktop(t *testing.T) {
	m, p, svc := desktopTestModel(t)
	ref := InstanceRef{Fleet: "alpha", Instance: "dev"}
	m.runtime[ref.Key()] = &fleetgrpc.InstanceRuntime{Desktops: []*fleetgrpc.DesktopSession{
		{Id: desktopID1, Name: "work", Environment: "xfce"},
	}}
	m.sessionStore.SetExpanded(ref, false)
	p.buildRows(m)
	p.Update(m, key('a'))
	load := p.Update(m, tea.KeyMsg{Type: tea.KeyCtrlT})
	p.Update(m, load())
	p.textInput.SetValue(" work ")
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	if p.Update(m, enter) != nil || p.mode != viewCreateSession || !strings.Contains(p.renderCreateSessionDialog(m), "already exists") {
		t.Fatal("known duplicate should keep the desktop dialog open")
	}
	p.textInput.SetValue("")
	svc.streams = []*desktopStreamStub{{events: []*fleetgrpc.CreateDesktopEvent{
		{Ready: &fleetgrpc.DesktopSession{Id: desktopID2, Name: "xfce-1"}},
	}}}
	run := p.Update(m, enter)
	m.handleDesktopProgress(run().(desktopProgressMsg))
	if !m.sessionStore.IsExpanded(ref) || !slices.Contains(rowKinds(p), rowDesktop) || svc.created[0].GetName() != "" {
		t.Fatal("starting an auto-named desktop from a collapsed instance should reveal its sessions")
	}
}

func TestDesktopDialogDiscardsLateProbeAndRetries(t *testing.T) {
	m, p, svc := desktopTestModel(t)
	open := func() tea.Cmd {
		p.Update(m, key('a'))
		return p.Update(m, tea.KeyMsg{Type: tea.KeyCtrlT})
	}
	old := open()
	p.Update(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	fresh := open()
	p.Update(m, old())
	if p.newSession.options.reply != nil {
		t.Fatal("old catalog leaked into another dialog")
	}
	svc.listErr = status.Error(codes.Unimplemented, "missing RPC")
	p.Update(m, fresh())
	if !strings.Contains(p.renderCreateSessionDialog(m), "Update the Fleet daemon") {
		t.Fatal("old daemon has no upgrade hint")
	}
	svc.listErr = nil
	retry := p.Update(m, tea.KeyMsg{Type: tea.KeyEnter})
	p.Update(m, retry())
	if got := p.newSession.options.current().GetId(); got != "xfce" {
		t.Fatalf("after retry selected %q", got)
	}
}

func TestDesktopLaunchesStayIndependent(t *testing.T) {
	m, _, svc := desktopTestModel(t)
	svc.streams = []*desktopStreamStub{
		{events: []*fleetgrpc.CreateDesktopEvent{{Step: "Installing"}}},
		{events: []*fleetgrpc.CreateDesktopEvent{{Ready: &fleetgrpc.DesktopSession{Id: desktopID2, Name: "xfce-2"}}}},
	}
	ref := InstanceRef{Fleet: "alpha", Instance: "dev"}
	launch := func() desktopProgressMsg {
		return m.createDesktop(ref, svc.catalog.Environments[1], "")().(desktopProgressMsg)
	}
	first, second := launch(), launch()
	next := m.handleDesktopProgress(first)
	m.handleDesktopProgress(second)
	if len(svc.created) != 2 || svc.created[0].Name != "" || svc.created[1].Name != "" || len(m.desktopStarts) != 1 || m.desktopStarts[0] != first.start || svc.streams[0].ctx.Err() != nil {
		t.Fatal("duplicate auto-named launches interfered")
	}
	m.handleDesktopProgress(next().(desktopProgressMsg))
	if len(m.desktopStarts) != 0 || !strings.Contains(m.message, "without reporting a ready desktop") {
		t.Fatalf("truncated stream left a phantom launch: %q", m.message)
	}
	before := m.message
	m.handleDesktopProgress(second)
	if m.message != before {
		t.Fatal("stale completion replaced the active status")
	}
}

func TestDesktopRowsUseStableIDsAndLeaveTerminalAlone(t *testing.T) {
	m, p, svc := desktopTestModel(t)
	ref := InstanceRef{Fleet: "alpha", Instance: "dev"}
	tmux := lastSession{sessionName: "dev~work", groupID: "work"}
	m.sessionStore.SetLastActive(ref, tmux)
	rt := &fleetgrpc.InstanceRuntime{
		Fleet: "alpha", Instance: "dev",
		Sessions: []*fleetgrpc.TmuxSession{{Name: tmux.sessionName}},
		Desktops: []*fleetgrpc.DesktopSession{
			{Id: desktopID1, Name: "work", Environment: "kde", EnvironmentName: "KDE Plasma"},
			{Id: desktopID2, Name: "dev~work", Environment: "kde"},
		},
	}
	newModel, _ := m.Update(runtimeChangedMsg{runtime: []*fleetgrpc.InstanceRuntime{rt}})
	*m = newModel.(model)
	if got := rowKinds(p); !slices.Equal(got, []rowKind{rowFleetHeader, rowInstance, rowSession, rowDesktop, rowDesktop, rowNewSession, rowSettings}) {
		t.Fatalf("unexpected rows %v", got)
	}
	if v := p.View(m); !strings.Contains(v, "▣ work · KDE Plasma") || !strings.Contains(v, "▣ dev~work · kde") {
		t.Fatalf("desktop rows missing:\n%s", v)
	}
	p.dlg.fleet, p.dlg.inst = ref.Fleet, ref.Instance
	if !strings.Contains(p.renderConfirmRebuildDialog(m), "ends all desktop sessions") {
		t.Fatal("missing desktop session warning on rebuild")
	}

	p.cursor = 4
	p.textInput.SetValue("old")
	p.Update(m, key('r'))
	if p.textInput.Value() != "dev~work" || p.textInput.Position() != len("dev~work") {
		t.Fatal("desktop rename should edit the full display name from the end")
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	p.textInput.SetValue("work")
	if p.Update(m, enter) != nil || p.mode != viewRenameSession || !strings.Contains(p.renderRenameSessionDialog(m), "already exists") {
		t.Fatal("renaming to another desktop's name should keep the dialog open")
	}
	p.textInput.SetValue("new.name")
	p.Update(m, enter)()
	if svc.rename.GetName() != "new.name" || svc.rename.GetId() != desktopID2 || svc.rename.GetFleet() != "alpha" || svc.rename.GetInstance() != "dev" {
		t.Fatalf("wrong rename: %v", svc.rename)
	}
	rt.Desktops[1].Name = "new.name"
	rt.Desktops[0], rt.Desktops[1] = rt.Desktops[1], rt.Desktops[0]
	p.buildRows(m)
	if p.cursor != 3 || p.currentRow().desktopID != desktopID2 {
		t.Fatal("cursor left the renamed desktop after sorting")
	}
	p.Update(m, key('d'))
	if !strings.Contains(p.renderConfirmDeleteSessionDialog(m), "Unsaved") {
		t.Fatal("desktop deletion needs a warning")
	}
	p.Update(m, key('n'))
	if svc.stop != nil {
		t.Fatal("cancel stopped the desktop")
	}
	p.Update(m, key('d'))
	p.cursor = 4 // selection moves while the confirmation is open
	p.Update(m, key('y'))()
	if svc.stop.GetId() != desktopID2 || svc.stop.GetFleet() != "alpha" || svc.stop.GetInstance() != "dev" {
		t.Fatalf("stopped wrong session: %v", svc.stop)
	}
	if active, ok := m.sessionStore.LastActive(ref); !ok || active != tmux {
		t.Fatalf("desktop actions changed the active terminal: %v", active)
	}

	p.cursor = 2
	p.Update(m, key('r'))
	if p.dlg.desktopID != "" || p.textInput.Value() != "work" {
		t.Fatal("terminal rename retained desktop ID")
	}
	p.Update(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	p.Update(m, key('d'))
	if p.dlg.desktopID != "" {
		t.Fatal("terminal deletion retained desktop ID")
	}
}

func TestDesktopOpenUsesSelectedEndpointAndHeadlessShowsCommand(t *testing.T) {
	m, p, _ := desktopTestModel(t)
	m.runtime["alpha/dev"] = &fleetgrpc.InstanceRuntime{Desktops: []*fleetgrpc.DesktopSession{{Id: desktopID1, Name: "first"}}}
	p.buildRows(m)
	p.cursor = 2
	const target = "alpha/dev/" + desktopID1
	t.Setenv("DISPLAY", ":42")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("FLEET_SSH", "ssh://selected")
	orig := launchDesktopGUI
	launchDesktopGUI = func(_ context.Context, arg string, env []string) error {
		if arg != target || !slices.Contains(env, "FLEET_SSH=ssh://selected") {
			t.Fatalf("bad launch target or endpoint: %q", arg)
		}
		return nil
	}
	t.Cleanup(func() { launchDesktopGUI = orig })
	cmd := p.Update(m, tea.KeyMsg{Type: tea.KeyEnter})
	t.Setenv("FLEET_SSH", "ssh://another")
	result := cmd().(desktopActionMsg)
	if !strings.Contains(result.message, "Opened first") {
		t.Fatal(result.message)
	}
	m.watchGen++
	m.message = "new endpoint"
	updated, _ := m.Update(result)
	if updated.(model).message != "new endpoint" {
		t.Fatal("stale completion overwrote status after an Armada switch")
	}
	if runtime.GOOS != "darwin" {
		t.Setenv("DISPLAY", "")
		if p.Update(m, key(' ')) != nil || !strings.Contains(renderMessage(m.message, 80), "\nfleet gui --desktop "+target) {
			t.Fatalf("headless TUI did not explain how to connect: %q", m.message)
		}
	}
}
