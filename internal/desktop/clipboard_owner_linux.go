package desktop

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

// xclip and wl-copy fork a selection owner that must outlive the request and
// even the viewer. Start these processes under the desktop's subreaper so
// replacing the selection does not leave zombies in containers without init.
func (clip guestClipboard) set(ctx context.Context, dir string, text []byte) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "clipboard.sock"))
	if errors.Is(err, os.ErrNotExist) {
		// Sessions created by older supervisors have no clipboard socket.
		return clip.startOwner(ctx, text)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if _, err := conn.Write((ClipboardFrame{Code: ClipboardSet, Text: string(text)}).Encode()); err != nil {
		return err
	}
	reply, err := ReadClipboardFrame(conn)
	if err != nil {
		return err
	}
	if reply.Code == ExitClipboardFallback {
		return errClipboardUnsupported
	}
	if reply.Code != 0 {
		return errors.New(reply.Text)
	}
	return nil
}

func (clip guestClipboard) startOwner(ctx context.Context, text []byte) error {
	cmd := clip.command(ctx, true, "UTF8_STRING")
	cmd.Stdin = bytes.NewReader(text)
	// Leave stdout/stderr on /dev/null so the selection owner cannot hold
	// open the exec stream or log any clipboard data.
	return cmd.Run()
}

// Only the supervisor's main goroutine may start processes because it also
// calls wait4. Limit how long a local client can block it with a partial frame.
func listenClipboard(ctx context.Context, dir string, requests chan<- net.Conn) (net.Listener, error) {
	listener, err := privateListener(dir, "clipboard.sock")
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			select {
			case requests <- conn:
			case <-ctx.Done():
				_ = conn.Close()
				return
			}
		}
	}()
	return listener, nil
}

func serveClipboardSet(ctx context.Context, dir, environment string, conn net.Conn) {
	defer conn.Close()
	msg, err := ReadClipboardFrame(conn)
	if err != nil || msg.Code != ClipboardSet {
		return
	}
	clip, err := sessionClipboard(dir, "/tmp", environment)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		err = clip.startOwner(ctx, []byte(msg.Text))
	}
	reply := ClipboardFrame{Code: helperStatus(err)}
	if err != nil {
		reply.Text = err.Error()
	}
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write(reply.Encode())
}
