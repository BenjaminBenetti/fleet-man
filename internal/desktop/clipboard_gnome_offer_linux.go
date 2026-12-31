package desktop

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

type gnomeSelection struct {
	conn    *dbus.Conn
	path    dbus.ObjectPath
	signals chan *dbus.Signal
}

// GNOME 49's GJS viewer does not relay clipboard notifications to Xvnc.
// Observe only ownership metadata during one copy shortcut. Do not start
// another input device, set the selection, or request its contents.
func watchGNOMESelection(ctx context.Context, dir string) *gnomeSelection {
	const viewer = "gnome49\n"
	marker := filepath.Join(dir, "run", "fleet-wayland-clipboard")
	if file := displayFile(marker, 0); file == nil || file.Size() != int64(len(viewer)) {
		return nil
	}
	if mode, err := os.ReadFile(marker); err != nil || string(mode) != viewer {
		return nil
	}
	conn, session, err := createMutterSession(ctx, dir, 250*time.Millisecond)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	const iface = mutterRemote + ".Session"
	// Mutter announces the existing selection on EnableClipboard. Wait for a
	// round trip on the same connection before listening for a new offer.
	if session.CallWithContext(ctx, iface+".EnableClipboard", dbus.FlagNoAutoStart, map[string]dbus.Variant{}).Err != nil ||
		session.CallWithContext(ctx, "org.freedesktop.DBus.Peer.Ping", dbus.FlagNoAutoStart).Err != nil ||
		conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(mutterRemote), dbus.WithMatchObjectPath(session.Path()),
			dbus.WithMatchInterface(iface), dbus.WithMatchMember("SelectionOwnerChanged")) != nil {
		_ = conn.Close()
		return nil
	}
	s := &gnomeSelection{conn, session.Path(), make(chan *dbus.Signal, 8)}
	conn.Signal(s.signals)
	return s
}

func (s *gnomeSelection) Changed() bool {
	for {
		select {
		case signal, ok := <-s.signals:
			if !ok {
				return false
			}
			if signal.Path != s.path || signal.Name != mutterRemote+".Session.SelectionOwnerChanged" || len(signal.Body) != 1 {
				continue
			}
			options, _ := signal.Body[0].(map[string]dbus.Variant)
			// Mutter 49 encodes mime-types as a one-field tuple (as).
			// Clearing the selection omits that field entirely.
			var types struct{ Names []string }
			if mime, ok := options["mime-types"]; ok && mime.Store(&types) == nil && len(types.Names) > 0 {
				return true
			}
		default:
			return false
		}
	}
}

func (s *gnomeSelection) Close() {
	_ = s.conn.Close()
}
