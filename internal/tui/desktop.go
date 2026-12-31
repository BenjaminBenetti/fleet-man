package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// All desktop operations use the selected daemon, including desktop creation
// when fleet runs in a terminal with no display. Only viewing needs a GUI.
var desktopClient = func(ctx context.Context, endpoint string) (fleetgrpc.FleetServiceClient, error) {
	conn, err := dialMutation(ctx)
	if err != nil {
		return nil, err
	}
	// A command queued before an Armada switch must never launch or stop
	// something on a same-named instance of the newly selected daemon.
	if endpoint != armadaCurrentKey() {
		return nil, context.Canceled
	}
	return conn.Service(), nil
}

// Package managers and launch scripts can include terminal escapes in their
// errors. Keep them out of the local terminal and the row layout.
func desktopText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s)))
}

func desktopError(err error) string {
	if status.Code(err) == codes.Unimplemented {
		return "Update the Fleet daemon to use desktop sessions."
	}
	return desktopText(status.Convert(err).Message())
}

// A desktopStart is a single create request, even when another one has
// exactly the same name, environment and instance. The server assigns its ID.
type desktopStart struct {
	cancel context.CancelFunc
	label  string
	step   string
}

type desktopProgressMsg struct {
	start  *desktopStart
	stream fleetgrpc.FleetService_CreateDesktopClient
	event  *fleetgrpc.CreateDesktopEvent
	err    error
}

func (m *model) createDesktop(ref InstanceRef, env *fleetgrpc.DesktopEnvironment, name string) tea.Cmd {
	req := &fleetgrpc.CreateDesktopRequest{
		Fleet: ref.Fleet, Instance: ref.Instance, Name: name, Environment: env.GetId(),
	}
	// A first install can download a complete desktop. The daemon owns
	// package-manager timeouts; leave it time to report the actual failure.
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Minute)
	start := &desktopStart{cancel: cancel, label: ref.Key() + " · " + desktopText(env.GetName()), step: "Preparing desktop…"}
	if name != "" {
		start.label += " · " + name
	}
	m.desktopStarts = append(m.desktopStarts, start)
	endpoint := armadaCurrentKey()
	return func() tea.Msg {
		svc, err := desktopClient(ctx, endpoint)
		if err != nil {
			return desktopProgressMsg{start: start, err: err}
		}
		stream, err := svc.CreateDesktop(ctx, req)
		if err != nil {
			return desktopProgressMsg{start: start, err: err}
		}
		return start.next(stream)
	}
}

func (s *desktopStart) next(stream fleetgrpc.FleetService_CreateDesktopClient) desktopProgressMsg {
	ev, err := stream.Recv()
	return desktopProgressMsg{start: s, stream: stream, event: ev, err: err}
}

func (m *model) handleDesktopProgress(msg desktopProgressMsg) tea.Cmd {
	i := slices.Index(m.desktopStarts, msg.start)
	if i < 0 {
		return nil // finished, or its daemon was switched away
	}
	if msg.err == nil && msg.event.GetReady() == nil {
		if step := desktopText(msg.event.GetStep()); step != "" {
			msg.start.step = step
		}
		return func() tea.Msg { return msg.start.next(msg.stream) }
	}
	msg.start.cancel()
	m.desktopStarts = slices.Delete(m.desktopStarts, i, i+1)
	if msg.err != nil {
		if errors.Is(msg.err, io.EOF) {
			msg.err = errors.New("the server ended the launch without reporting a ready desktop")
		}
		m.message = fmt.Sprintf("Could not start %s — %s", msg.start.label, desktopError(msg.err))
	} else {
		m.message = fmt.Sprintf("Desktop %s is ready. Select it and press Enter to open it in Fleet GUI.", desktopText(msg.event.GetReady().GetName()))
	}
	return nil
}

type desktopActionMsg struct {
	gen     int
	message string
}

// Keep potentially slow commands off the event loop. Watch is authoritative
// for session rows, including a rename or a stop from a different client.
func (m *model) desktopAction(action, success string, run func(context.Context) error) tea.Cmd {
	m.message = action + "…"
	gen := m.watchGen
	return func() tea.Msg {
		// The first GUI launch may need to download Electron.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		message := success
		if err := run(ctx); err != nil {
			message = action + " failed — " + desktopError(err)
		}
		return desktopActionMsg{gen: gen, message: message}
	}
}

func (m *model) renameDesktop(ref InstanceRef, id, name string) tea.Cmd {
	endpoint := armadaCurrentKey()
	return m.desktopAction("Renaming desktop", "Renamed desktop to "+name, func(ctx context.Context) error {
		svc, err := desktopClient(ctx, endpoint)
		if err != nil {
			return err
		}
		_, err = svc.RenameDesktop(ctx, &fleetgrpc.RenameDesktopRequest{Fleet: ref.Fleet, Instance: ref.Instance, Id: id, Name: name})
		return err
	})
}

func (m *model) stopDesktop(ref InstanceRef, id, name string) tea.Cmd {
	endpoint := armadaCurrentKey()
	return m.desktopAction("Stopping desktop "+name, "Deleted desktop "+name, func(ctx context.Context) error {
		svc, err := desktopClient(ctx, endpoint)
		if err != nil {
			return err
		}
		_, err = svc.StopDesktop(ctx, &fleetgrpc.StopDesktopRequest{Fleet: ref.Fleet, Instance: ref.Instance, Id: id})
		return err
	})
}

var launchDesktopGUI = func(ctx context.Context, target string, env []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, self, "gui", "--desktop", target)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		if detail := desktopText(string(out)); detail != "" {
			return errors.New(detail)
		}
		return err
	}
	return nil
}

func (m *model) openDesktop(r row) tea.Cmd {
	target := r.fleetName + "/" + r.instance.Name + "/" + r.desktopID
	if runtime.GOOS != "darwin" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		m.message = "On a computer with a display, connect to this daemon and run\nfleet gui --desktop " + shellquote.CommandWord(target)
		return nil
	}
	// Capture the endpoint now, before another key can switch daemons.
	env := os.Environ()
	return m.desktopAction("Opening desktop "+r.sessionName, "Opened "+r.sessionName+" in Fleet GUI", func(ctx context.Context) error {
		return launchDesktopGUI(ctx, target, env)
	})
}
