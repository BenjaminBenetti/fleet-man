package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"
)

const mutterRemote = "org.gnome.Mutter.RemoteDesktop"

// dbus-run-session creates a private Unix socket. Never follow a fallback
// address or use the calling process's session or system bus.
var gnomeBusAddress = regexp.MustCompile(`^unix:(path|abstract)=/tmp/dbus-[a-zA-Z0-9]+(,guid=[a-f0-9]{32})?$`)

type gnomePointer struct {
	conn    *dbus.Conn
	session dbus.BusObject
}

// A second, input-only session leaves the viewer's virtual monitor and
// absolute pointer intact. Mutter drops the device when this client leaves.
func newGNOMEPointer(ctx context.Context, dir string) (pointerDevice, error) {
	conn, session, err := createMutterSession(ctx, dir, 3*time.Second)
	if err != nil {
		return nil, err
	}
	p := &gnomePointer{conn, session}
	if err := p.call("Start"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return p, nil
}

// Create a private session without starting an input device. The caller
// chooses the capabilities and closes its connection to release the session.
func createMutterSession(ctx context.Context, dir string, timeout time.Duration) (_ *dbus.Conn, _ dbus.BusObject, err error) {
	run := filepath.Join(dir, "run")
	marker := filepath.Join(run, "fleet-gnome-bus")
	if file := displayFile(marker, 0); file == nil || file.Size() > 256 || displayFile(run, os.ModeDir) == nil {
		return nil, nil, errors.New("GNOME mouse capture requires a new desktop session")
	}
	addr, err := os.ReadFile(marker)
	if err != nil || !gnomeBusAddress.Match(addr) {
		return nil, nil, errors.New("invalid GNOME session bus address")
	}
	conn, err := dbus.Dial(string(addr), dbus.WithContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()

	// Bound authentication as well as the calls that create the session.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if err = conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))}); err != nil {
		return nil, nil, err
	}
	if err = conn.Hello(); err != nil {
		return nil, nil, err
	}
	service := conn.Object(mutterRemote, "/org/gnome/Mutter/RemoteDesktop")
	var path dbus.ObjectPath
	if err = service.CallWithContext(ctx, mutterRemote+".CreateSession", dbus.FlagNoAutoStart).Store(&path); err != nil {
		return nil, nil, err
	}
	return conn, conn.Object(mutterRemote, path), nil
}

func (p *gnomePointer) call(method string, args ...any) error {
	ctx, cancel := context.WithTimeout(p.conn.Context(), 2*time.Second)
	defer cancel()
	return p.session.CallWithContext(ctx, mutterRemote+".Session."+method, dbus.FlagNoAutoStart, args...).Err
}

func (p *gnomePointer) Move(dx, dy int16) error {
	return p.call("NotifyPointerMotionRelative", float64(dx), float64(dy))
}

func (p *gnomePointer) Button(button byte, down bool) error {
	if button >= 4 && button <= 7 {
		if !down {
			return nil
		}
		// X11 orders the wheel buttons as up, down, left and right.
		axis := uint32((button - 4) / 2)
		step := int32(button%2)*2 - 1
		return p.call("NotifyPointerAxisDiscrete", axis, step)
	}
	return p.call("NotifyPointerButton", int32(pointerButtonCode(button)), down)
}

func (p *gnomePointer) Close() error {
	defer p.conn.Close()
	return p.call("Stop")
}
