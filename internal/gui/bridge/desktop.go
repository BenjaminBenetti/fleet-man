package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/BenjaminBenetti/fleet-man/internal/execstream"
	"github.com/gorilla/websocket"
)

type desktopClipboardResult struct {
	Text    string `json:"text,omitempty"`
	RFB     bool   `json:"rfb,omitempty"`
	Changed bool   `json:"changed,omitempty"`
}

// A nested compositor can own a different clipboard from the outer X server.
// Ask the helper in this specific session. Only an explicit fallback should
// use the viewer's RFB clipboard. Keep clipboard contents out of argv and logs.
func (b *Bridge) desktopClipboard(c *Call, raw json.RawMessage) (any, error) {
	var p struct {
		instanceRef
		ID        string `json:"id"`
		Gen       *int   `json:"gen"`
		Direction string `json:"direction"`
		Text      string `json:"text"`
	}
	if err := bind(raw, &p); err != nil {
		return nil, err
	}
	if p.Fleet == "" || p.Instance == "" || !desktop.ValidID(p.ID) || p.Gen == nil ||
		(p.Direction != "get" && p.Direction != "before-copy" && p.Direction != "set") || (p.Direction != "set" && p.Text != "") {
		return nil, errors.New("invalid desktop clipboard request")
	}
	if len(p.Text) > desktop.MaxClipboardBytes || strings.ContainsRune(p.Text, 0) {
		return nil, errors.New("the desktop clipboard accepts up to 256 KiB of text")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	if *p.Gen != b.link.generation() {
		return nil, errors.New("switched to another fleet")
	}
	svc, err := b.link.service(ctx)
	if err != nil {
		return nil, err
	}
	target := clipboardTarget{instanceRef: p.instanceRef, id: p.ID, gen: *p.Gen}
	result, err := c.Session.transferClipboard(ctx, svc, target, p.Direction, p.Text)
	if *p.Gen != b.link.generation() {
		return nil, errors.New("switched to another fleet")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return result, err
}

// Older Fleet helpers support individual transfers only. The viewer still
// needs to distinguish the helper's explicit RFB fallback from a failure.
func (target clipboardTarget) oneShot(ctx context.Context, svc fleetgrpc.FleetServiceClient, direction, text string) (desktopClipboardResult, error) {
	out := &cappedBuffer{limit: desktop.MaxClipboardBytes}
	detail := &cappedBuffer{limit: 512}
	code, err := execstream.Run(ctx, svc, execstream.Options{
		Fleet: target.Fleet, Instance: target.Instance, Argv: desktop.ClipboardArgs(target.id, direction, len(text)), Quiet: true,
		Stdin: strings.NewReader(text), Stdout: out, Stderr: detail,
	})
	if code == 0 && err == nil && direction == "get" {
		if out.over || !utf8.Valid(out.Bytes()) || strings.ContainsRune(out.String(), 0) {
			return desktopClipboardResult{}, errors.New("the desktop clipboard accepts up to 256 KiB of text")
		}
		return desktopClipboardResult{Text: out.String()}, nil
	}
	if err != nil && code == 0 {
		return desktopClipboardResult{}, err
	}
	return clipboardResult(code, detail.String(), false)
}

func clipboardResult(code int, text string, get bool) (desktopClipboardResult, error) {
	switch {
	case code == desktop.ClipboardChanged && get:
		return desktopClipboardResult{Text: text, Changed: true}, nil
	case code == desktop.ExitClipboardFallback:
		return desktopClipboardResult{RFB: true}, nil
	case code == desktop.ExitNotFound:
		return desktopClipboardResult{}, errors.New("desktop session ended")
	case code != 0:
		if message := strings.TrimSpace(text); message != "" {
			return desktopClipboardResult{}, errors.New(message)
		}
		return desktopClipboardResult{}, errors.New("the desktop clipboard is unavailable")
	case get:
		return desktopClipboardResult{Text: text}, nil
	default:
		return desktopClipboardResult{}, nil
	}
}

// serveDesktop carries an RFB stream or an explicitly captured mouse on the
// GUI's authenticated loopback listener. The desktop's socket is private. Only
// the session id crosses this boundary, never a path, command or VNC port.
// Keep the framebuffer off the main WebSocket so a busy desktop cannot block
// the renderer's terminal input, Watch events or other desktops.
func (b *Bridge) serveDesktop(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(w, r) {
		return
	}
	q := r.URL.Query()
	fleet, instance, id := q.Get("fleet"), q.Get("instance"), q.Get("id")
	gen, err := strconv.Atoi(q.Get("gen"))
	if err != nil || fleet == "" || instance == "" || !desktop.ValidID(id) {
		http.Error(w, "invalid desktop", http.StatusBadRequest)
		return
	}
	if gen != b.link.generation() {
		http.Error(w, "switched to another fleet", http.StatusConflict)
		return
	}
	argv := desktop.AttachArgs(id)
	switch q.Get("channel") {
	case "":
	case "pointer":
		argv = desktop.PointerArgs(id)
	default:
		http.Error(w, "invalid desktop channel", http.StatusBadRequest)
		return
	}
	// As on /ws, the token is the credential. The renderer has a custom origin.
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, WriteBufferSize: 32 << 10}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	context.AfterFunc(ctx, func() { _ = ws.Close() })
	ws.SetReadLimit(1 << 20)
	pipe := &desktopPipe{ws: ws, cancel: cancel}
	dial, done := context.WithTimeout(ctx, instanceCommandTimeout)
	svc, err := b.link.service(dial)
	done()
	if err != nil {
		pipe.close(websocket.CloseTryAgainLater, "Could not reach the fleet daemon")
		return
	}
	// The connection is pinned now. A later switch closes it.
	if gen != b.link.generation() {
		pipe.close(websocket.CloseGoingAway, "Switched to another fleet")
		return
	}
	stderr := &cappedBuffer{limit: 1024}
	code, err := execstream.Run(ctx, svc, execstream.Options{
		Fleet: fleet, Instance: instance, Argv: argv, Quiet: true,
		Stdin: pipe, Stdout: pipe, Stderr: stderr,
	})
	if ctx.Err() != nil {
		return
	}
	switch {
	case q.Get("channel") == "pointer" && code == 0 && err == nil:
		pipe.close(websocket.CloseNormalClosure, "Mouse released")
	case code == desktop.ExitNotFound || (code == 0 && err == nil):
		pipe.close(websocket.CloseNormalClosure, "Desktop session ended")
	case stderr.Len() > 0:
		pipe.close(websocket.CloseInternalServerErr, stderr.String())
	default:
		pipe.close(websocket.CloseInternalServerErr, "Lost the connection to the desktop")
	}
}

// desktopPipe adapts binary messages to Exec's stdin and stdout. There is one
// reader and one writer. Each side backpressures the other without queues.
type desktopPipe struct {
	ws     *websocket.Conn
	cancel context.CancelFunc
	reader io.Reader
}

func (p *desktopPipe) Read(buf []byte) (int, error) {
	for {
		if p.reader == nil {
			kind, reader, err := p.ws.NextReader()
			if err != nil || kind != websocket.BinaryMessage {
				if err == nil {
					p.close(websocket.CloseUnsupportedData, "Expected binary desktop data")
				}
				// A detached viewer may have been idle. Cancel the Exec
				// immediately instead of waiting for another display update.
				p.cancel()
				return 0, io.EOF
			}
			p.reader = reader
		}
		n, err := p.reader.Read(buf)
		if err == io.EOF { // end of this message
			p.reader = nil
			if n == 0 {
				continue
			}
			return n, nil
		}
		if err != nil {
			p.cancel()
		}
		return n, err
	}
}

func (p *desktopPipe) Write(buf []byte) (int, error) {
	_ = p.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := p.ws.WriteMessage(websocket.BinaryMessage, buf); err != nil {
		return 0, err
	}
	return len(buf), nil
}

func (p *desktopPipe) close(code int, reason string) {
	// A Close frame allows at most 123 bytes of UTF-8 after the status.
	reason = strings.ToValidUTF8(strings.TrimSpace(reason[:min(123, len(reason))]), "")
	_ = p.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
}
