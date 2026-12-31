package desktop

import (
	"context"
	"fmt"
	"net"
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
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := dialDesktopWayland(ctx, dir, env)
	if err != nil {
		return nil, err
	}
	p := &waylandPointer{Conn: conn, wlr: env == "hyprland"}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	protocol := "org_kde_kwin_fake_input"
	if p.wlr {
		protocol = "zwlr_virtual_pointer_manager_v1"
	}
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
	globals, err := wlRegistry(p.Conn, protocol)
	if err != nil {
		return err
	}
	name := globals[protocol]
	if name == 0 {
		return fmt.Errorf("desktop does not offer %s", protocol)
	}
	bind := wlBind(name, protocol, 4)
	if p.wlr {
		return wlSync(p.Conn, append(bind, wlRequest(4, 0, wlWords(0, 5))...), 6, nil)
	}
	auth := wlRequest(4, 0, wlString("Fleet"), wlString("Forward captured mouse input"))
	return wlSync(p.Conn, append(bind, auth...), 5, nil)
}

// Wait for the compositor to process button releases before disconnecting
// the virtual device. No round trips are needed during motion.
func (p *waylandPointer) Close() error {
	defer p.Conn.Close()
	if err := p.SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		return err
	}
	return wlSync(p.Conn, nil, 3, nil)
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
