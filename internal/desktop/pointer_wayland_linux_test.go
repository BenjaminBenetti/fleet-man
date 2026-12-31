package desktop

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A local Wayland server exercises discovery, binding, event framing and
// signed motion without a GPU, compositor, or access to the host display.
func TestWaylandPointer(t *testing.T) {
	for _, tc := range []struct {
		env, socket, protocol string
	}{
		{"kde", "wayland-0", "org_kde_kwin_fake_input"},
		{"hyprland", "wayland-1", "zwlr_virtual_pointer_manager_v1"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			dir := t.TempDir()
			run := filepath.Join(dir, "run")
			if err := os.Mkdir(run, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			t.Setenv("WAYLAND_DISPLAY", "wrong")
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(run, tc.socket), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			deadline := time.Now().Add(5 * time.Second)
			_ = listener.SetDeadline(deadline)
			done := make(chan error, 1)
			go func() {
				p, err := newWaylandPointer(t.Context(), dir, tc.env)
				if err == nil {
					err = p.Move(-32768, 32767)
					for _, b := range []byte{1, 8, 4, 7} {
						for _, down := range []bool{true, false} {
							if err == nil {
								err = p.Button(b, down)
							}
						}
					}
					if closeErr := p.Close(); err == nil {
						err = closeErr
					}
				}
				done <- err
			}()
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(deadline)
			expect := func(object, op uint32) []byte {
				t.Helper()
				var header [2]uint32
				if err := binary.Read(conn, binary.NativeEndian, &header); err != nil {
					t.Fatal(err)
				}
				if header[0] != object || header[1]&0xffff != op || header[1]>>16 < 8 {
					t.Fatalf("header %x, want object %d opcode %d", header, object, op)
				}
				body := make([]byte, (header[1]>>16)-8)
				if _, err := io.ReadFull(conn, body); err != nil {
					t.Fatal(err)
				}
				return body
			}
			expect(1, 1) // get_registry
			expect(1, 0) // sync
			global := wlRequest(2, 0, wlWords(79), wlString(tc.protocol), wlWords(2))
			if _, err := conn.Write(append(global, wlWords(3, 12<<16, 0)...)); err != nil {
				t.Fatal(err)
			}
			bind := expect(2, 0)
			if !bytes.Equal(bind, bytes.Join([][]byte{wlWords(79), wlString(tc.protocol), wlWords(1, 4)}, nil)) {
				t.Fatalf("bad registry bind %x", bind)
			}
			wlr := tc.env == "hyprland"
			request := expect(4, 0)
			if wlr && !bytes.Equal(request, wlWords(0, 5)) || !wlr && !bytes.HasPrefix(request, wlString("Fleet")) {
				t.Fatalf("bad input setup %x", request)
			}
			callback := binary.NativeEndian.Uint32(expect(1, 0))
			if _, err := conn.Write(wlWords(callback, 12<<16, 0)); err != nil {
				t.Fatal(err)
			}
			event := func(op, x, y uint32, step ...uint32) {
				t.Helper()
				obj := uint32(4)
				want := []uint32{x, y}
				if wlr {
					obj = 5
					if op == 1 {
						op = 0
					} else if op == 3 {
						op = 7
						want = append(want, step...)
					}
				}
				body := expect(obj, op)
				if wlr {
					body = body[4:] // timestamp
					expect(5, 4)    // frame
				}
				if !bytes.Equal(body, wlWords(want...)) {
					t.Fatalf("event %d: got %x, want %x", op, body, want)
				}
			}
			event(1, 0xff800000, 0x007fff00)
			event(2, 0x110, 1)
			event(2, 0x110, 0)
			event(2, 0x113, 1)
			event(2, 0x113, 0)
			event(3, 0, 0xfffff600, 0xffffffff)
			event(3, 1, 10<<8, 1)
			closeCallback := binary.NativeEndian.Uint32(expect(1, 0))
			if _, err := conn.Write(wlWords(closeCallback, 12<<16, 0)); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if n, err := conn.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatalf("unexpected events after wheel release: %d, %v", n, err)
			}
		})
	}
}

func TestWaylandPointerRejectsInvalidEvents(t *testing.T) {
	for _, event := range [][]byte{
		wlWords(3, 8<<16),     // malformed callback
		wlWords(2, 4<<16),     // less than a header
		wlWords(1, 8<<16),     // display.error
		wlWords(3, 12<<16, 0), // no matching global
	} {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_, _ = io.CopyN(io.Discard, server, 24)
			_, _ = server.Write(event)
		}()
		p := waylandPointer{Conn: client}
		if err := p.bind("org_kde_kwin_fake_input"); err == nil {
			t.Fatal("accepted malformed or unsupported Wayland setup")
		}
		_ = client.Close()
	}
}
