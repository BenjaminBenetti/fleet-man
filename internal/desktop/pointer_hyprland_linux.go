package desktop

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
)

// Removing any virtual pointer drops the focused application's pointer lock
// in Hyprland 0.53. Let the supervisor retain one pointer from its first use
// until logout. A viewer only borrows it, releasing its buttons on detach.
type borrowedPointer struct {
	pointerDevice
	failed bool
}

func (*borrowedPointer) Close() error { return nil }

func (p *borrowedPointer) Move(dx, dy int16) error {
	err := p.pointerDevice.Move(dx, dy)
	p.failed = p.failed || err != nil
	return err
}

func (p *borrowedPointer) Button(button byte, down bool) error {
	err := p.pointerDevice.Button(button, down)
	p.failed = p.failed || err != nil
	return err
}

func listenHyprlandPointer(ctx context.Context, dir string) (net.Listener, error) {
	listener, err := privateListener(dir, "pointer.sock")
	if err != nil {
		return nil, err
	}
	go serveHyprlandPointers(ctx, listener, func() (pointerDevice, error) {
		return newWaylandPointer(ctx, dir, "hyprland")
	})
	return listener, nil
}

func serveHyprlandPointers(ctx context.Context, listener net.Listener, open func() (pointerDevice, error)) {
	available := make(chan pointerDevice, 1)
	available <- nil // Create it lazily, only for a viewer that needs it.
	for {
		conn, err := listener.Accept()
		if err != nil {
			break
		}
		select {
		case device := <-available:
			go func() {
				defer conn.Close()
				if device == nil {
					device, _ = open()
				}
				if device != nil {
					guest := &borrowedPointer{pointerDevice: device}
					_ = pointerLoop(ctx, guest, conn, conn)
					// Keep the device on a viewer disconnect, but replace
					// a broken compositor connection on the next request.
					if guest.failed {
						_ = device.Close()
						device = nil
					}
				}
				available <- device
			}()
		default:
			// Another viewer is already capturing this desktop.
			_ = conn.Close()
		}
	}
	if device := <-available; device != nil {
		_ = device.Close()
	}
}

func relayHyprlandPointer(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	if displayFile(path, os.ModeSocket) == nil {
		return errors.New("invalid desktop pointer socket")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if _, err := io.CopyN(out, conn, 1); err != nil {
		return errors.New("Hyprland mouse capture is unavailable or already in use")
	}
	go func() {
		_, _ = io.Copy(conn, in)
		_ = conn.(*net.UnixConn).CloseWrite()
	}()
	// The supervisor closes after the explicit stop marker even when the
	// backend keeps stdin open.
	_, err = io.Copy(io.Discard, conn)
	return err
}
