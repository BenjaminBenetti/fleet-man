package desktop

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"golang.org/x/sys/unix"
)

// Keep one authenticated X connection per capture. XTEST relative motion
// generates raw signed deltas even while the visible cursor is at an edge.
type xPointer struct {
	conn   *xgb.Conn
	socket net.Conn
	stop   func() bool
}

const xPointerTimeout = 3 * time.Second

func newXPointer(ctx context.Context, dir string) (pointerDevice, error) {
	if displayFile(dir, os.ModeDir) == nil {
		return nil, errors.New("missing private desktop directory")
	}
	display, err := sessionXDisplay(dir, "/tmp")
	if err != nil {
		return nil, err
	}
	authPath := filepath.Join(dir, "Xauthority")
	if info := displayFile(authPath, 0); info == nil || info.Size() != int64(len(xauthorityHeader)+16) {
		return nil, errors.New("invalid desktop Xauthority")
	}
	auth, err := os.ReadFile(authPath)
	if err != nil {
		return nil, err
	}
	cookie, ok := bytes.CutPrefix(auth, []byte(xauthorityHeader))
	if !ok || len(cookie) != 16 {
		return nil, errors.New("invalid desktop Xauthority")
	}
	socket, err := dialXPointer(ctx, dir, "/tmp", "X"+display[1:])
	if err != nil {
		return nil, err
	}
	_ = socket.SetDeadline(time.Now().Add(xPointerTimeout))
	stop := context.AfterFunc(ctx, func() {
		// Allow pointerLoop to release held buttons. Per-request deadlines
		// must not extend this grace period after cancellation.
		time.AfterFunc(250*time.Millisecond, func() { _ = socket.Close() })
	})
	conn, err := xgb.NewConnNetWithCookieHex(socket, hex.EncodeToString(cookie))
	if err != nil {
		stop()
		_ = socket.Close()
		return nil, err
	}
	p := &xPointer{conn: conn, socket: socket, stop: stop}
	// X broadcasts keyboard map changes even to input-only clients. An
	// undrained XGB event queue eventually blocks replies on long captures.
	go func() {
		for {
			if event, err := conn.WaitForEvent(); event == nil && err == nil {
				return
			}
		}
	}()
	if err := xtest.Init(conn); err != nil {
		_ = p.Close()
		return nil, err
	}
	_ = socket.SetDeadline(time.Time{})
	if err := ctx.Err(); err != nil {
		_ = p.Close()
		return nil, err
	}
	return p, nil
}

// Prefer the private hardlink, so a reused display number cannot redirect
// input to another desktop. A separately mounted /tmp/.X11-unix prevents
// hardlinks. In that case verify the lock and the listener's Linux session
// before sending the cookie or any input.
func dialXPointer(ctx context.Context, dir, tmp, name string) (net.Conn, error) {
	var dialer net.Dialer
	private := filepath.Join(dir, "."+name)
	if _, err := os.Lstat(private); !os.IsNotExist(err) {
		if displayFile(private, os.ModeSocket) == nil {
			return nil, errors.New("invalid private desktop X socket")
		}
		return dialer.DialContext(ctx, "unix", private)
	}
	lock := private + "-lock"
	info := displayFile(lock, 0)
	if info == nil || info.Size() > 11 || !os.SameFile(info, displayFile(filepath.Join(tmp, "."+name+"-lock"), 0)) {
		return nil, errors.New("missing private desktop X lock")
	}
	pid, err := os.ReadFile(lock)
	if err != nil {
		return nil, err
	}
	sid, err := strconv.Atoi(string(bytes.TrimSpace(pid)))
	if err != nil || sid <= 1 {
		return nil, errors.New("invalid desktop X lock")
	}
	path := filepath.Join(tmp, ".X11-unix", name)
	c, err := dialer.DialContext(ctx, "unix", path)
	if errors.Is(err, os.ErrNotExist) {
		// Some Xvnc builds only bind the Linux abstract socket when
		// displays are created concurrently. Verify that peer as well.
		c, err = dialer.DialContext(ctx, "unix", "@"+path)
	}
	if err != nil {
		return nil, err
	}
	raw, err := c.(*net.UnixConn).SyscallConn()
	var peer *unix.Ucred
	if err == nil {
		err = raw.Control(func(fd uintptr) {
			peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		})
	}
	if err == nil && peer != nil && int(peer.Uid) == os.Getuid() && peer.Pid > 0 {
		if actual, err := unix.Getsid(int(peer.Pid)); err == nil && actual == sid {
			return c, nil
		}
	}
	_ = c.Close()
	return nil, errors.New("X server does not belong to this desktop session")
}

// Checked input synchronizes with the X server. Bound the round trip in
// case a guest holds XGrabServer, then remove the deadline while idle.
func (p *xPointer) input(event, detail byte, dx, dy int16) error {
	if err := p.socket.SetDeadline(time.Now().Add(xPointerTimeout)); err != nil {
		return err
	}
	if err := xtest.FakeInputChecked(p.conn, event, detail, 0, 0, dx, dy, 0).Check(); err != nil {
		return err
	}
	return p.socket.SetDeadline(time.Time{})
}

func (p *xPointer) Move(dx, dy int16) error {
	const relative = 1
	return p.input(xproto.MotionNotify, relative, dx, dy)
}

func (p *xPointer) Button(button byte, down bool) error {
	if button < 1 || button > 9 {
		return errors.New("invalid X pointer button")
	}
	event := byte(xproto.ButtonRelease)
	if down {
		event = xproto.ButtonPress
	}
	return p.input(event, button, 0, 0)
}

func (p *xPointer) Close() error {
	p.stop()
	_ = p.socket.SetDeadline(time.Now().Add(time.Second))
	p.conn.Close()
	return nil
}
