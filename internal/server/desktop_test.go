package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
	"github.com/BenjaminBenetti/fleet-man/internal/protoconv"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// desktopRig substitutes for exactly the commands sent to the instance. No
// test runs a real package manager, sudo or the host's desktop helper.
type desktopRig struct {
	backend.Backend
	dir        string
	user       string
	root       bool
	install    string
	transfer   func() error
	extraProbe string

	mu       sync.Mutex
	sessions []desktop.Session
	installs int
	asRoot   int
	stages   int
}

func newDesktopRig(t *testing.T) *desktopRig {
	t.Helper()
	isolateFleetDir(t)
	seedExecInstance(t)
	b := &desktopRig{
		dir: t.TempDir(), user: "sudo",
		install: "echo '==> Preparing dependencies'; touch installed",
	}
	old := desktopBackend
	desktopBackend = func(*fleet.Instance) backend.Backend { return b }
	t.Cleanup(func() { desktopBackend = old })
	return b
}

func (b *desktopRig) StageFleet(_ string, beforeRefresh func() error) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.transfer != nil {
		if err := b.transfer(); err != nil {
			return false, err
		}
		if err := beforeRefresh(); err != nil {
			return false, err
		}
	}
	b.stages++
	return false, nil
}

func (b *desktopRig) RootCapable() bool { return b.root }

func (b *desktopRig) RootExecCommand(_ string, argv []string) *backend.Cmd {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !strings.Contains(argv[2], `HOME="${HOME:-/root}"`) {
		panic("desktop install might create root-owned files under the user home")
	}
	b.asRoot++
	return b.installCommand(argv)
}

func (b *desktopRig) installCommand(argv []string) *backend.Cmd {
	if len(argv) != 4 || argv[0] != "sh" || !strings.Contains(argv[2], "timeout") || !strings.Contains(argv[3], "apt-get") {
		panic("unexpected desktop install command")
	}
	b.installs++
	cmd := exec.Command("sh", "-c", b.install)
	cmd.Dir = b.dir
	return backend.NewCmd(cmd, nil)
}

func desktopReply(payload any) *backend.Cmd {
	b, _ := json.Marshal(payload)
	return backend.NewCmd(exec.Command("printf", "%s", string(b)), nil)
}

func (b *desktopRig) ExecCommandQuiet(_ string, argv []string) *backend.Cmd {
	b.mu.Lock()
	defer b.mu.Unlock()
	if slices.Equal(argv, []string{"sh", "-c", desktop.ProbeScript()}) {
		out := "FLEET_DESKTOP_PROBE\nID=debian\nVERSION_ID=13\nPRETTY_NAME=Debian 13\nUSER=" + b.user + "\nHAVE=apt-get\n"
		out += b.extraProbe
		if _, err := os.Stat(filepath.Join(b.dir, "installed")); err == nil {
			out += "HAVE=Xtigervnc dbus-run-session xkbcomp xprop startxfce4 xfwm4 xfce4-panel xfdesktop\n"
		}
		return backend.NewCmd(exec.Command("printf", "%s", out), nil)
	}
	if argv[0] == "sh" {
		return b.installCommand(argv)
	}
	if !slices.Equal(argv[:2], []string{fleetlaunch.RemotePath, "desktop-helper"}) {
		panic("unexpected desktop command")
	}
	switch argv[2] {
	case "create":
		d := desktop.Session{ID: argv[3], Environment: argv[4], Name: argv[5]}
		for _, other := range b.sessions {
			if other.Name == d.Name {
				return backend.NewCmd(exec.Command("sh", "-c", "echo duplicate >&2; exit 4"), nil)
			}
		}
		if d.Name == "" {
			d.Name = fmt.Sprintf("%s-%d", d.Environment, len(b.sessions)+1)
		}
		b.sessions = append(b.sessions, d)
		return desktopReply(d)
	case "list":
		return desktopReply(b.sessions)
	case "rename", "stop":
		for i, d := range b.sessions {
			if d.ID != argv[3] {
				continue
			}
			if argv[2] == "rename" {
				b.sessions[i].Name = argv[4]
			} else {
				b.sessions = slices.Delete(b.sessions, i, i+1)
			}
			return desktopReply(d)
		}
		return backend.NewCmd(exec.Command("sh", "-c", "echo missing >&2; exit 3"), nil)
	}
	panic("unexpected desktop-helper operation")
}

func newDesktopClient(t *testing.T) (*service, fleetgrpc.FleetServiceClient) {
	t.Helper()
	svc, client, cleanup := newTestServer(t)
	t.Cleanup(cleanup)
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	svc.hub.post(func(h *hub) { h.setState(protoconv.StateToProto(st)) })
	return svc, client
}

func openDesktopStream(t *testing.T, client fleetgrpc.FleetServiceClient, env, name string) grpc.ServerStreamingClient[fleetgrpc.CreateDesktopEvent] {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := client.CreateDesktop(ctx, &fleetgrpc.CreateDesktopRequest{
		Fleet: "alpha", Instance: "i1", Environment: env, Name: name,
	})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func drainDesktop(t *testing.T, stream grpc.ServerStreamingClient[fleetgrpc.CreateDesktopEvent], want codes.Code) (*fleetgrpc.DesktopSession, string) {
	t.Helper()
	var steps []string
	var ready *fleetgrpc.DesktopSession
	for {
		e, err := stream.Recv()
		if err == io.EOF {
			if want != codes.OK || ready == nil {
				t.Fatalf("unexpected end of desktop stream, ready=%v, expected %s", ready, want)
			}
			return ready, strings.Join(steps, "\n")
		}
		if err != nil {
			if status.Code(err) != want || ready != nil {
				t.Fatalf("desktop error = %v, expected %s", err, want)
			}
			return nil, err.Error()
		}
		if ready != nil || (e.GetStep() == "") == (e.GetReady() == nil) {
			t.Fatalf("malformed desktop progress event %v", e)
		}
		if ready = e.GetReady(); ready == nil {
			if e.GetLaunching() != strings.HasPrefix(e.GetStep(), "Starting ") {
				t.Fatalf("wrong cancellation state on %v", e)
			}
			steps = append(steps, e.GetStep())
		}
	}
}

func TestDesktopAcceleratorGuidance(t *testing.T) {
	p, err := desktop.ParseProbe("FLEET_DESKTOP_PROBE\nID=arch\nHAVE=pacman\nUSER=sudo\n", false)
	if err != nil {
		t.Fatal(err)
	}
	env, err := desktopChoice(p, "hyprland")
	if err == nil || !env.MissingAccelerator {
		t.Fatalf("expected a missing render device, got %+v, %v", env, err)
	}
	for _, tc := range []struct {
		provider fleet.BackendType
		settings bool
		detail   string
	}{
		{fleet.BackendDevcontainer, true, "rebuild"},
		{fleet.BackendKubernetes, true, "Auto"},
		{fleet.BackendCoder, false, "template"},
		{fleet.BackendCodespaces, false, "machine"},
	} {
		option := desktopOption(env, tc.provider)
		if option.CanRequestAccelerator != tc.settings || !strings.Contains(option.UnavailableReason, tc.detail) {
			t.Errorf("%s: %v", tc.provider, option)
		}
	}
	other := desktop.Environment{ID: "hyprland", UnavailableReason: "needs a non-root user"}
	if got := desktopOption(other, fleet.BackendDevcontainer); got.CanRequestAccelerator || got.UnavailableReason != other.UnavailableReason {
		t.Errorf("unrelated requirement should not recommend a GPU: %v", got)
	}
}

func TestDesktopRPCsInstallOnceAndManageIndependentDisplays(t *testing.T) {
	b := newDesktopRig(t)
	b.user, b.root = "user", true // Kubernetes with a root class, no sudo
	s, c := newDesktopClient(t)
	list := func() *fleetgrpc.DesktopEnvironment {
		reply, err := c.ListDesktopEnvironments(t.Context(), &fleetgrpc.ListDesktopEnvironmentsRequest{Fleet: "alpha", Instance: "i1"})
		if err != nil || reply.GetDistro() != "Debian 13" {
			t.Fatalf("environments = %v, %v", reply, err)
		}
		for _, e := range reply.GetEnvironments() {
			if e.GetId() == "xfce" {
				return e
			}
		}
		t.Fatal("no Xfce")
		return nil
	}
	if e := list(); e.GetInstalled() || e.GetUnavailableReason() != "" || b.installs != 0 || b.stages != 0 {
		t.Fatalf("the read-only check installed packages or marked Xfce unavailable: %v", e)
	}
	one, steps := drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.OK)
	if !strings.Contains(steps, "Preparing dependencies") || !list().GetInstalled() {
		t.Fatalf("missing install or progress: %q", steps)
	}
	two, steps := drainDesktop(t, openDesktopStream(t, c, "xfce", "  second screen  "), codes.OK)
	if !desktop.ValidID(one.GetId()) || !desktop.ValidID(two.GetId()) || one.GetId() == two.GetId() ||
		one.GetName() != "xfce-1" || two.GetName() != "second screen" || two.GetEnvironmentName() != "Xfce" {
		t.Fatalf("desktop identities = %+v, %+v", one, two)
	}
	if b.installs != 1 || b.asRoot != 1 || strings.Contains(steps, "Installing") {
		t.Fatalf("installs=%d root=%d steps=%q", b.installs, b.asRoot, steps)
	}
	drainDesktop(t, openDesktopStream(t, c, "xfce", "second screen"), codes.AlreadyExists)
	desktops := func() []*fleetgrpc.DesktopSession {
		return runtimeSnapshot(s.hub)["alpha/i1"].GetDesktops()
	}
	if d := desktops(); len(d) != 2 || d[1].GetId() != two.GetId() {
		t.Fatalf("runtime after creation = %v", d)
	}
	if _, err := c.RenameDesktop(t.Context(), &fleetgrpc.RenameDesktopRequest{Fleet: "alpha", Instance: "i1", Id: one.GetId(), Name: "new 🖥 name"}); err != nil {
		t.Fatal(err)
	}
	if d := desktops(); len(d) != 2 || d[0].GetId() != one.GetId() || d[0].GetName() != "new 🖥 name" {
		t.Fatalf("runtime after rename = %v", d)
	}
	stop := &fleetgrpc.StopDesktopRequest{Fleet: "alpha", Instance: "i1", Id: one.GetId()}
	if _, err := c.StopDesktop(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	if d := desktops(); len(d) != 1 || d[0].GetId() != two.GetId() {
		t.Fatalf("runtime after stop = %v", d)
	}
	if _, err := c.StopDesktop(t.Context(), stop); status.Code(err) != codes.NotFound {
		t.Fatalf("missing desktop error = %v", err)
	}
}

func TestDesktopConcurrentCreatesWaitForOneInstall(t *testing.T) {
	b := newDesktopRig(t)
	b.install = "echo '==> Installing now'; while [ ! -e release ]; do sleep 0.05; done; touch installed"
	_, c := newDesktopClient(t)
	release := func() { _ = os.WriteFile(filepath.Join(b.dir, "release"), nil, 0600) }
	defer release()
	one := openDesktopStream(t, c, "xfce", "")
	for {
		event, err := one.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if event.GetStep() == "Installing now" {
			break
		}
	}
	two := openDesktopStream(t, c, "xfce", "")
	if event, err := two.Recv(); err != nil || !strings.Contains(event.GetStep(), "Waiting") {
		t.Fatalf("second client = %v, %v", event, err)
	}
	release()
	a, _ := drainDesktop(t, one, codes.OK)
	d, _ := drainDesktop(t, two, codes.OK)
	if a.GetId() == d.GetId() || b.installs != 1 || b.asRoot != 0 {
		t.Fatalf("same UID install = %d, root=%d, ready = %v, %v", b.installs, b.asRoot, a, d)
	}
}

func TestDesktopMixedPreinstalledEnvironments(t *testing.T) {
	b := newDesktopRig(t)
	b.user = "user"
	b.extraProbe = `RENDER=yes
GNOME=x11
HAVE=Xtigervnc dbus-run-session xkbcomp xprop Xwayland xdotool xwininfo xev awk
HAVE=startplasma-x11 kwin_x11 plasmashell gnome-shell gdbus gsettings xterm Hyprland hyprctl kwin_wayland foot wofi
HAVE=mate-session mate-panel marco startlxqt lxqt-panel openbox cinnamon-session cinnamon
`
	_, c := newDesktopClient(t)
	ids := make(map[string]bool)
	for _, env := range []string{"kde", "gnome", "hyprland", "mate", "lxqt", "cinnamon", "kde"} {
		d, _ := drainDesktop(t, openDesktopStream(t, c, env, ""), codes.OK)
		if ids[d.GetId()] || d.GetEnvironment() != env || d.GetEnvironmentName() != desktop.EnvironmentName(env) {
			t.Fatalf("unexpected %s desktop: %v", env, d)
		}
		ids[d.GetId()] = true
	}
	if b.installs != 0 || len(b.sessions) != len(ids) {
		t.Fatalf("installs %d sessions %v", b.installs, b.sessions)
	}
}

func TestDesktopDisconnectDuringInstallFinishesPackagesOnly(t *testing.T) {
	b := newDesktopRig(t)
	b.install = "echo '==> Transaction started'; sleep 0.05; touch installed"
	s, c := newDesktopClient(t)
	inst, err := desktopInstance("alpha", "i1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = s.prepareDesktop(ctx, "alpha", "xfce", inst, b, func(step string) {
		if step == "Transaction started" {
			cancel()
		}
	})
	if status.Code(err) != codes.Canceled || b.stages != 0 {
		t.Fatalf("disconnected setup: %v, staged %d times", err, b.stages)
	}
	// No sudo or privileged exec is needed once packages are present.
	b.user = "user"
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.OK)
	if b.installs != 1 || b.stages != 1 || len(b.sessions) != 1 {
		t.Fatalf("retry: installs %d stages %d sessions %v", b.installs, b.stages, b.sessions)
	}
}

func TestDesktopValidatesBeforeInstalling(t *testing.T) {
	b := newDesktopRig(t)
	b.user = "user"
	_, c := newDesktopClient(t)
	drainDesktop(t, openDesktopStream(t, c, "xfce; touch /tmp/unwanted", ""), codes.InvalidArgument)
	drainDesktop(t, openDesktopStream(t, c, "xfce", "bad\nname"), codes.InvalidArgument)
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.FailedPrecondition)
	if _, err := c.StopDesktop(t.Context(), &fleetgrpc.StopDesktopRequest{Fleet: "alpha", Instance: "i1", Id: "../.."}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad id = %v", err)
	}
	if _, err := c.RenameDesktop(t.Context(), &fleetgrpc.RenameDesktopRequest{Id: strings.Repeat("a", 32), Name: " "}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("blank name = %v", err)
	}
	if _, err := c.ListDesktopEnvironments(t.Context(), &fleetgrpc.ListDesktopEnvironmentsRequest{Fleet: "alpha", Instance: "absent"}); status.Code(err) != codes.NotFound {
		t.Fatalf("absent instance = %v", err)
	}
	if err := state.Update(func(st *state.State) error {
		st.Fleets["alpha"].Instances[0].Status = fleet.StatusStopped
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.FailedPrecondition)
	if b.installs != 0 || b.stages != 0 || len(b.sessions) != 0 {
		t.Error("invalid request changed instance")
	}
}

func TestDesktopFailedInstallCanRetry(t *testing.T) {
	b := newDesktopRig(t)
	_, c := newDesktopClient(t)
	b.install = "yes padding | head -n 2000; echo 'mirror unreachable https://user:secret@repo.example' >&2; exit 4"
	_, err := drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.Unavailable)
	if !strings.Contains(err, "mirror unreachable") || strings.Contains(err, "secret") || len(err) > 5000 {
		t.Fatalf("expected bounded error tail, got %q", err)
	}
	b.install = "exit 0"
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.FailedPrecondition)
	if len(b.sessions) > 0 {
		t.Error("launched a desktop whose post-install verification failed")
	}
	b.install = "touch installed"
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.OK)
}

func TestDesktopExecCancellationAndProgress(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := backend.NewCmd(exec.Command("sh", "-c", "echo '==> hello'; exec sleep 30"), nil)
	_, _, err := desktopExec(ctx, cmd, 2*time.Second, "cancel", func(s string) {
		if s == "hello" {
			cancel()
		}
	})
	if status.Code(err) != codes.Canceled {
		t.Fatalf("cancelled command = %v", err)
	}
	var steps []string
	w := &desktopLog{step: func(s string) { steps = append(steps, s) }}
	_, _ = w.Write(bytes.Repeat([]byte("n"), 100000))
	for _, s := range []string{"\n==", "> one", "\r\npackage output\n==> two\n==> ", "three\n"} {
		_, _ = w.Write([]byte(s))
	}
	if w.buf.Len() > 4096 || !slices.Equal(steps, []string{"one", "two", "three"}) {
		t.Fatalf("log size = %d, steps = %q", w.buf.Len(), steps)
	}
	steps = nil
	for _, line := range []string{"Get:1 https://private.host", "Get:2 another", "Unpacking packages", "  (3/20) Installing p", "Installing p", "Setting up p"} {
		_, _ = w.Write([]byte(line + "\n"))
	}
	if !slices.Equal(steps, []string{"Downloading desktop packages", "Unpacking desktop packages", "Installing desktop packages", "Configuring desktop packages"}) {
		t.Fatalf("package events = %q", steps)
	}
}

func TestDesktopReplacedDuringTransfer(t *testing.T) {
	b := newDesktopRig(t)
	b.transfer = func() error {
		return state.Update(func(st *state.State) error {
			st.Fleets["alpha"].Instances[0].ContainerID = "replacement"
			return nil
		})
	}
	_, c := newDesktopClient(t)
	drainDesktop(t, openDesktopStream(t, c, "xfce", ""), codes.Aborted)
	if b.stages != 0 || len(b.sessions) != 0 {
		t.Fatalf("changed replacement: stages %d sessions %v", b.stages, b.sessions)
	}
}

func TestDesktopRejectsDamagedRegistry(t *testing.T) {
	valid := `{"id":"0123456789abcdef0123456789abcdef","environment":"kde","name":"one"}`
	for _, bad := range []string{"", "[{}]", "[" + valid + "," + valid + "]", "[" + strings.Replace(valid, "kde", "evil", 1) + "]"} {
		if _, err := parseDesktopSessionsJSON(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	got, err := parseDesktopSessionsJSON("[" + valid + "]")
	if err != nil || len(got) != 1 || got[0].GetEnvironmentName() != "KDE Plasma" {
		t.Fatalf("valid registry = %v, %v", got, err)
	}
}

func TestDesktopSetupCancelAndReplacement(t *testing.T) {
	newDesktopRig(t)
	inst, err := desktopInstance("alpha", "i1")
	if err != nil {
		t.Fatal(err)
	}
	key := backendCacheKey(inst)
	release, err := lockDesktopSetup(t.Context(), key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = lockDesktopSetup(ctx, key, func(string) { cancel() })
	if status.Code(err) != codes.Canceled {
		t.Fatalf("cancelled waiter = %v", err)
	}
	if err := state.Update(func(st *state.State) error {
		st.Fleets["alpha"].Instances[0].ContainerID = "replacement"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := checkDesktopInstance("alpha", inst); status.Code(err) != codes.Aborted {
		t.Fatalf("did not reject a replaced container: %v", err)
	}
}

type desktopSSH struct{ backend.Backend }

func (desktopSSH) ExecCommandQuiet(_ string, argv []string) *backend.Cmd {
	line := strings.Join(backend.AppendRemoteCommand(nil, argv), " ")
	return backend.NewCmd(exec.Command("sh", "-c", line), nil)
}

func TestDesktopPreservesArgumentsAcrossLoginShell(t *testing.T) {
	for _, typ := range []fleet.BackendType{fleet.BackendCoder, fleet.BackendCodespaces} {
		inst := &fleet.Instance{Backend: typ}
		name := "Jane's $HOME $(echo injected) \"quoted\""
		cmd := desktopCommand(inst, desktopSSH{}, []string{"printf", "<%s>", name, ""})
		got, err := cmd.Output()
		if err != nil || string(got) != "<"+name+"><>" {
			t.Errorf("%s changed desktop arguments to %q, error %v", typ, got, err)
		}
	}
}

type desktopPipeSSH struct{ backend.Backend }

func (desktopPipeSSH) PipeExecCommand(_ string, _ []string) *backend.Cmd {
	return backend.NewCmd(exec.Command("cat"), nil)
}

func TestDesktopAttachSelectsBinaryPipe(t *testing.T) {
	refuseHostExec(t)
	inst := &fleet.Instance{Backend: fleet.BackendCodespaces}
	argv := desktop.AttachArgs(strings.Repeat("a", 32))
	stream, err := startExecStream(t.Context(), desktopPipeSSH{}, inst, &fleetgrpc.ExecStart{Argv: argv})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	payload := []byte("RFB 003.008\n\x00\x04\r\n\xff")
	if _, err := stream.Stdin().Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := stream.Stdin().Close(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(stream.Stdout())
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary payload = %q, %v", got, err)
	}
	if code, err := stream.Wait(); err != nil || code != 0 {
		t.Fatalf("stream exit = %d, %v", code, err)
	}
}
