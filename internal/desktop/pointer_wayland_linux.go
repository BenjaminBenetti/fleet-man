package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// An X11 pointer warp in the outer viewer produces no relative motion
// inside nested Wayland. Open only this session's compositor, as its user.
type waylandPointer struct {
	net.Conn
	wlr bool
}

func newWaylandPointer(ctx context.Context, dir, env string) (pointerDevice, error) {
	var socket, protocol string
	switch env {
	case "kde":
		socket, protocol = "wayland-0", "org_kde_kwin_fake_input"
	case "hyprland":
		// wayland-0 is Hyprland's parent KWin.
		socket, protocol = "wayland-1", "zwlr_virtual_pointer_manager_v1"
	default:
		return nil, errors.New("unsupported Wayland pointer environment")
	}
	run := filepath.Join(dir, "run")
	path := filepath.Join(run, socket)
	if displayFile(dir, os.ModeDir) == nil || displayFile(run, os.ModeDir) == nil || displayFile(path, os.ModeSocket) == nil {
		return nil, errors.New("no private Wayland display for mouse capture")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	p := &waylandPointer{Conn: conn, wlr: env == "hyprland"}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = p.bind(protocol)
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return p, nil
}

// Objects 1, 2 and 3 are wl_display, wl_registry and the first sync callback.
// Bind v1 as object 4 and, for the WLR protocol, create a pointer on the
// default seat as object 5.
func (p *waylandPointer) bind(protocol string) error {
	name, err := p.sync(wlRequest(1, 1, wlWords(2)), 3, protocol)
	if err != nil {
		return err
	}
	if name == 0 {
		return fmt.Errorf("desktop does not offer %s", protocol)
	}
	bind := wlRequest(2, 0, wlWords(name), wlString(protocol), wlWords(1, 4))
	if p.wlr {
		_, err = p.sync(append(bind, wlRequest(4, 0, wlWords(0, 5))...), 6, "")
	} else {
		auth := wlRequest(4, 0, wlString("Fleet"), wlString("Forward captured mouse input"))
		_, err = p.sync(append(bind, auth...), 5, "")
	}
	return err
}

// Wait for the compositor to process button releases before disconnecting
// the virtual device. No round trips are needed during motion.
func (p *waylandPointer) Close() error {
	defer p.Conn.Close()
	if err := p.SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		return err
	}
	_, err := p.sync(nil, 3, "")
	return err
}

func (p *waylandPointer) sync(request []byte, callback uint32, protocol string) (uint32, error) {
	if _, err := p.Write(append(request, wlRequest(1, 0, wlWords(callback))...)); err != nil {
		return 0, err
	}
	var name uint32
	var header [8]byte
	u32 := binary.NativeEndian.Uint32
	for {
		if _, err := io.ReadFull(p, header[:]); err != nil {
			return 0, err
		}
		object, packed := u32(header[:]), u32(header[4:])
		size := int(packed >> 16)
		if size < 8 || size%4 != 0 {
			return 0, errors.New("invalid Wayland event size")
		}
		data := make([]byte, size-8)
		if _, err := io.ReadFull(p, data); err != nil {
			return 0, err
		}
		if uint16(packed) != 0 {
			continue
		}
		switch object {
		case 1: // wl_display.error
			return 0, errors.New("Wayland compositor rejected pointer setup")
		case 2: // wl_registry.global: name, interface, version
			n := len(protocol) + 1
			if len(data) == 12+((n+3)&^3) && u32(data[4:]) == uint32(n) &&
				string(data[8:8+n]) == protocol+"\x00" && u32(data[len(data)-4:]) > 0 {
				name = u32(data)
			}
		case callback: // wl_callback.done
			if len(data) != 4 {
				return 0, errors.New("invalid Wayland callback")
			}
			return name, nil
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

func (p *waylandPointer) Move(dx, dy int16) error {
	// Both protocols take signed 24.8 fixed-point deltas.
	return p.send(1, 0, uint32(dx)<<8, uint32(dy)<<8)
}

func (p *waylandPointer) Button(button byte, down bool) error {
	if button >= 4 && button <= 7 {
		if !down {
			return nil
		}
		axis := uint32((button - 4) / 2) // 0 vertical, 1 horizontal
		step := int32(1)
		if button%2 == 0 {
			step = -1 // up or left
		}
		// KWin's axis uses ten units per notch. WLR's axis_discrete
		// also carries the signed number of notches.
		return p.send(3, 7, axis, uint32(step*10)<<8, uint32(step))
	}
	state := uint32(0)
	if down {
		state = 1
	}
	return p.send(2, 2, pointerButtonCode(button), state)
}

// The opcodes follow the request order in the v1 interfaces defined by
// KDE's fake-input.xml and wlr-virtual-pointer-unstable-v1.xml.
func (p *waylandPointer) send(kdeOp, wlrOp, a, b uint32, discrete ...uint32) error {
	if err := p.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if !p.wlr {
		_, err := p.Write(wlRequest(4, kdeOp, wlWords(a, b)))
		return err
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		return err
	}
	event := wlRequest(5, wlrOp, wlWords(uint32(now.Nano()/1e6), a, b), wlWords(discrete...))
	_, err := p.Write(append(event, wlRequest(5, 4)...)) // frame
	return err
}
