package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"time"
)

// A short-lived observer for one copy shortcut. A fresh clipboard offer can
// carry identical bytes. A terminal interrupt produces no offer at all.
// Never request the contents of an offer or inspect the primary selection.
type waylandSelection struct {
	conn     net.Conn
	callback uint32
}

const offerSyncTimeout = 250 * time.Millisecond

func watchWaylandSelection(ctx context.Context, dir, env string) *waylandSelection {
	ctx, cancel := context.WithTimeout(ctx, offerSyncTimeout)
	defer cancel()
	conn, err := dialDesktopWayland(ctx, dir, env)
	if err != nil {
		return nil
	}
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		_ = conn.Close()
		return nil
	}
	const seat, ext, wlr = "wl_seat", "ext_data_control_manager_v1", "zwlr_data_control_manager_v1"
	globals, err := wlRegistry(conn, seat, ext, wlr)
	manager := ext
	if globals[manager] == 0 {
		manager = wlr
	}
	if err != nil || globals[seat] == 0 || globals[manager] == 0 {
		_ = conn.Close()
		return nil
	}
	// Both v1 protocols use get_data_device(new_id, seat). Drain the
	// initial selection before the viewer dispatches the shortcut.
	request := append(wlBind(globals[seat], seat, 4), wlBind(globals[manager], manager, 5)...)
	request = append(request, wlRequest(5, 1, wlWords(6, 4))...)
	s := &waylandSelection{conn: conn, callback: 6}
	if _, err := s.poll(request); err != nil {
		s.Close()
		return nil
	}
	return s
}

func (s *waylandSelection) poll(request []byte) (bool, error) {
	s.callback++
	changed := false
	err := wlSync(s.conn, request, s.callback, func(obj uint32, op uint16, data []byte) error {
		if obj == 6 {
			switch op {
			case 1: // selection(offer), with zero signalling a clear
				changed = len(data) == 4 && binary.NativeEndian.Uint32(data) != 0
			case 2: // finished
				return errors.New("Wayland selection observer stopped")
			}
		}
		return nil
	})
	return changed, err
}

func (s *waylandSelection) Changed() bool {
	if s == nil || s.conn.SetDeadline(time.Now().Add(offerSyncTimeout)) != nil {
		return false
	}
	changed, err := s.poll(nil)
	if err != nil {
		s.Close()
		return false
	}
	return changed
}

func (s *waylandSelection) Close() {
	if s != nil {
		_ = s.conn.Close()
	}
}
