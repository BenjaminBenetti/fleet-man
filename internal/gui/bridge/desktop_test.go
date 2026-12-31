package bridge

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
)

const testDesktopID = "11223344556677889900aabbccddeeff"

func desktopQuery(b *Bridge) url.Values {
	return url.Values{
		"token": {b.Token()}, "gen": {strconv.Itoa(b.link.generation())},
		"fleet": {"alpha"}, "instance": {"box"}, "id": {testDesktopID},
	}
}

func TestDesktopAuthorizationAndID(t *testing.T) {
	b, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	mux := b.routes()
	for _, tc := range []struct {
		key, value string
		want       int
	}{
		{"token", "", http.StatusForbidden},
		{"token", "other", http.StatusForbidden},
		{"id", "", http.StatusBadRequest},
		{"id", "../other/socket", http.StatusBadRequest},
		{"id", testDesktopID + "; ls", http.StatusBadRequest},
		{"channel", "exec", http.StatusBadRequest},
		{"instance", "", http.StatusBadRequest},
		{"fleet", "", http.StatusBadRequest},
		{"gen", "", http.StatusBadRequest},
		{"gen", strconv.Itoa(b.link.generation() + 1), http.StatusConflict},
	} {
		q := desktopQuery(b)
		q.Set(tc.key, tc.value)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest("GET", "/desktop?"+q.Encode(), nil))
		if res.Code != tc.want {
			t.Errorf("%s=%q: got %d, want %d", tc.key, tc.value, res.Code, tc.want)
		}
	}
}

type desktopStream = grpc.BidiStreamingServer[fleetgrpc.ExecIn, fleetgrpc.ExecOut]

func desktopViewer(t *testing.T, exec func(*fleetgrpc.ExecStart, desktopStream) error) *websocket.Conn {
	t.Helper()
	return desktopChannel(t, "", exec)
}

func desktopChannel(t *testing.T, channel string, exec func(*fleetgrpc.ExecStart, desktopStream) error) *websocket.Conn {
	t.Helper()
	d := startDaemon(t)
	d.mu.Lock()
	d.execStream = exec
	d.mu.Unlock()
	b, address := startBridge(t)
	q := desktopQuery(b)
	if channel != "" {
		q.Set("channel", channel)
	}
	q.Set("path", "/tmp/ignored.sock") // a renderer can't select an arbitrary socket
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(address, "http")+"/desktop?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	return ws
}

func TestDesktopPointerChannel(t *testing.T) {
	input := []byte{0xff, 0xf9, 0, 11, 0, 1, 0, 0, 0, 0, 0xff, 0xff}
	ws := desktopChannel(t, "pointer", func(start *fleetgrpc.ExecStart, s desktopStream) error {
		if start.GetFleet() != "alpha" || start.GetInstance() != "box" || start.GetTty() || !start.GetQuiet() ||
			!slices.Equal(start.GetArgv(), desktop.PointerArgs(testDesktopID)) {
			t.Errorf("unexpected pointer Exec start: %v", start)
		}
		if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: []byte{1}}}); err != nil {
			return err
		}
		var got []byte
		for len(got) < len(input) {
			msg, err := s.Recv()
			if err != nil {
				return err
			}
			got = append(got, msg.GetStdin()...)
		}
		if !bytes.Equal(got, input) {
			t.Errorf("pointer input changed in transit: %x", got)
		}
		return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{}}})
	})
	if kind, ready, err := ws.ReadMessage(); err != nil || kind != websocket.BinaryMessage || !bytes.Equal(ready, []byte{1}) {
		t.Fatalf("pointer ready: %d, %x, %v", kind, ready, err)
	}
	for _, packet := range [][]byte{input[:6], input[6:]} {
		if err := ws.WriteMessage(websocket.BinaryMessage, packet); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := ws.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseNormalClosure) || err.(*websocket.CloseError).Text != "Mouse released" {
		t.Fatalf("pointer close: %v", err)
	}
}

func TestDesktopExecBinaryAndDetach(t *testing.T) {
	input := bytes.Repeat([]byte{0x00, 0xff, 0x80, '\r', '\n'}, 15371)
	frame := bytes.Repeat([]byte{0x80, 0xff, 0x00, 0x03}, 32768)
	released := make(chan struct{})
	ws := desktopViewer(t, func(start *fleetgrpc.ExecStart, s desktopStream) error {
		defer close(released)
		if start.GetFleet() != "alpha" || start.GetInstance() != "box" || start.GetTty() || !start.GetQuiet() ||
			!slices.Equal(start.GetArgv(), desktop.AttachArgs(testDesktopID)) {
			t.Errorf("unexpected Exec start: %v", start)
		}
		out := func(b []byte) error {
			return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: b}})
		}
		if err := out([]byte("RFB 003.008\n")); err != nil {
			return err
		}
		var got []byte
		for len(got) < len(input) {
			msg, err := s.Recv()
			if err != nil {
				return err
			}
			got = append(got, msg.GetStdin()...)
		}
		if !bytes.Equal(got, input) {
			t.Error("input changed between viewer and desktop")
		}
		if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stderr{Stderr: []byte("diagnostic, not RFB")}}); err != nil {
			return err
		}
		if err := out(frame); err != nil {
			return err
		}
		<-s.Context().Done()
		return nil
	})
	read := func(want []byte) {
		t.Helper()
		kind, got, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(got, want) {
			t.Fatalf("read kind %d, %d bytes (want %d): %v", kind, len(got), len(want), err)
		}
	}
	read([]byte("RFB 003.008\n"))
	for _, data := range [][]byte{input[:1], nil, input[1:]} {
		if err := ws.WriteMessage(websocket.BinaryMessage, data); err != nil {
			t.Fatal(err)
		}
	}
	read(frame)
	_ = ws.Close()
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("detaching an idle desktop left its Exec RPC running")
	}
}

func TestDesktopRejectsText(t *testing.T) {
	ws := desktopViewer(t, func(_ *fleetgrpc.ExecStart, s desktopStream) error {
		<-s.Context().Done()
		return nil
	})
	if err := ws.WriteMessage(websocket.TextMessage, []byte("no text frames")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseUnsupportedData) {
		t.Fatalf("expected a binary-only stream, got %v", err)
	}
}

func TestDesktopHelperExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int32
		want int
	}{
		{"end", 0, websocket.CloseNormalClosure},
		{"missing", desktop.ExitNotFound, websocket.CloseNormalClosure},
		{"error", 1, websocket.CloseInternalServerErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := desktopViewer(t, func(_ *fleetgrpc.ExecStart, s desktopStream) error {
				detail := []byte("could not attach " + strings.Repeat("☃", 1000))
				if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stderr{Stderr: detail}}); err != nil {
					return err
				}
				return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{Code: tc.code}}})
			})
			_, _, err := ws.ReadMessage()
			if !websocket.IsCloseError(err, tc.want) {
				t.Fatalf("got %v, want close %d", err, tc.want)
			}
			if msg := err.(*websocket.CloseError).Text; !utf8.ValidString(msg) || len(msg) > 123 ||
				(tc.code == 1 && !strings.HasPrefix(msg, "could not attach")) {
				t.Errorf("bad helper close message: %q", msg)
			}
		})
	}
}

func TestDesktopClipboard(t *testing.T) {
	d := startDaemon(t)
	b, addr := startBridge(t)
	c := dial(t, b, addr)
	const text = " $HOME\nβ☃ \n"
	d.mu.Lock()
	d.execStream = func(start *fleetgrpc.ExecStart, s desktopStream) error {
		if start.GetFleet() != "alpha" || start.GetInstance() != "box" || !start.GetQuiet() || start.GetTty() {
			t.Errorf("unexpected clipboard target: %v", start)
		}
		if slices.Equal(start.GetArgv(), desktop.ClipboardStreamArgs(testDesktopID)) {
			// A helper from the previous release rejects the stream command.
			return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{Code: 1}}})
		}
		var in bytes.Buffer
		for {
			msg, err := s.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			in.Write(msg.GetStdin())
		}
		switch {
		case slices.Equal(start.GetArgv(), desktop.ClipboardArgs(testDesktopID, "set", len(text))):
			if in.String() != text {
				t.Error("clipboard text did not arrive intact over stdin")
			}
		case slices.Equal(start.GetArgv(), desktop.ClipboardArgs(testDesktopID, "get", 0)):
			if in.Len() != 0 {
				t.Error("read clipboard sent stdin")
			}
			if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: []byte(text)}}); err != nil {
				return err
			}
		default:
			t.Errorf("unexpected clipboard helper command: %q", start.GetArgv())
		}
		return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{}}})
	}
	d.mu.Unlock()
	p := map[string]any{"fleet": "alpha", "instance": "box", "id": testDesktopID, "gen": b.link.generation(), "direction": "set", "text": text}
	call := func(want desktopClipboardResult) {
		t.Helper()
		raw, werr := c.call("desktop.clipboard", p)
		var got desktopClipboardResult
		if werr != nil || json.Unmarshal(raw, &got) != nil || got != want {
			t.Fatalf("clipboard reply %+v, error %v, want %+v", got, werr, want)
		}
	}
	call(desktopClipboardResult{})
	p["direction"], p["text"] = "get", ""
	call(desktopClipboardResult{Text: text})
	p["direction"] = "before-copy"
	call(desktopClipboardResult{Text: text})
	p["direction"] = "get"
	d.mu.Lock()
	d.execStream = nil
	d.exec = func([]string) (string, int) { return "unused", desktop.ExitClipboardFallback }
	d.mu.Unlock()
	call(desktopClipboardResult{RFB: true})
	for _, out := range []string{strings.Repeat("x", desktop.MaxClipboardBytes+1), "x\xff", "y\x00z"} {
		d.mu.Lock()
		d.exec = func([]string) (string, int) { return out, 0 }
		d.mu.Unlock()
		if _, err := c.call("desktop.clipboard", p); err == nil {
			t.Errorf("accepted %d bytes of invalid clipboard output", len(out))
		}
	}
	d.mu.Lock()
	d.exec = func([]string) (string, int) { t.Error("ran invalid clipboard request"); return "", 0 }
	d.mu.Unlock()
	p["direction"] = "set"
	for key, bad := range map[string]any{
		"gen": b.link.generation() + 1, "id": "../another", "direction": "set; echo",
		"text": strings.Repeat("β", desktop.MaxClipboardBytes/2+1),
	} {
		old := p[key]
		p[key] = bad
		if _, err := c.call("desktop.clipboard", p); err == nil {
			t.Errorf("accepted invalid clipboard %s", key)
		}
		p[key] = old
	}
}
