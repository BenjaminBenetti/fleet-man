package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
)

// Use only the selected session's private compositor, ignoring the caller's
// WAYLAND_SOCKET and WAYLAND_DISPLAY. Hyprland runs under a parent KWin.
func dialDesktopWayland(ctx context.Context, dir, env string) (net.Conn, error) {
	var socket string
	switch env {
	case "kde":
		socket = "wayland-0"
	case "hyprland":
		socket = "wayland-1"
	default:
		return nil, errors.New("unsupported Wayland environment")
	}
	run := filepath.Join(dir, "run")
	path := filepath.Join(run, socket)
	if displayFile(dir, os.ModeDir) == nil || displayFile(run, os.ModeDir) == nil || displayFile(path, os.ModeSocket) == nil {
		return nil, errors.New("no private Wayland display")
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

// Use object 2 for the registry and 3 for the initial sync callback.
// Keep only the requested globals. All interfaces are bound at version 1.
func wlRegistry(conn net.Conn, protocols ...string) (map[string]uint32, error) {
	names := make(map[string]uint32)
	err := wlSync(conn, wlRequest(1, 1, wlWords(2)), 3, func(object uint32, op uint16, data []byte) error {
		if object == 2 && op == 0 { // wl_registry.global: name, interface, version
			u32 := binary.NativeEndian.Uint32
			for _, protocol := range protocols {
				n := len(protocol) + 1
				if len(data) == 12+((n+3)&^3) && u32(data[4:]) == uint32(n) &&
					string(data[8:8+n]) == protocol+"\x00" && u32(data[len(data)-4:]) > 0 {
					names[protocol] = u32(data)
				}
			}
		}
		return nil
	})
	return names, err
}

func wlBind(name uint32, protocol string, id uint32) []byte {
	return wlRequest(2, 0, wlWords(name), wlString(protocol), wlWords(1, id))
}

// Process events up to wl_display.sync on the same socket. No background
// reader is necessary for a bounded request and its reply.
func wlSync(conn net.Conn, request []byte, callback uint32, event func(uint32, uint16, []byte) error) error {
	if _, err := conn.Write(append(request, wlRequest(1, 0, wlWords(callback))...)); err != nil {
		return err
	}
	var header [8]byte
	u32 := binary.NativeEndian.Uint32
	for {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		object, packed := u32(header[:]), u32(header[4:])
		size, op := int(packed>>16), uint16(packed)
		if size < 8 || size%4 != 0 {
			return errors.New("invalid Wayland event size")
		}
		data := make([]byte, size-8)
		if _, err := io.ReadFull(conn, data); err != nil {
			return err
		}
		switch {
		case object == 1 && op == 0:
			return errors.New("Wayland compositor rejected request")
		case object == callback && op == 0:
			if len(data) != 4 {
				return errors.New("invalid Wayland callback")
			}
			return nil
		case event != nil:
			if err := event(object, op, data); err != nil {
				return err
			}
		}
	}
}

// Wayland uses native-endian words, NUL-terminated strings padded to
// four bytes, and an object + packed byte count/opcode for each request.
func wlWords(words ...uint32) []byte {
	b := make([]byte, 4*len(words))
	for i, word := range words {
		binary.NativeEndian.PutUint32(b[i*4:], word)
	}
	return b
}

func wlString(value string) []byte {
	n := len(value) + 1
	b := make([]byte, 4+((n+3)&^3))
	binary.NativeEndian.PutUint32(b, uint32(n))
	copy(b[4:], value)
	return b
}

func wlRequest(object, opcode uint32, args ...[]byte) []byte {
	b := make([]byte, 8, 64)
	binary.NativeEndian.PutUint32(b, object)
	for _, arg := range args {
		b = append(b, arg...)
	}
	binary.NativeEndian.PutUint32(b[4:], uint32(len(b))<<16|opcode)
	return b
}
