package desktop_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

type size struct {
	width, height uint16
}

func (c instance) checkSize(id string, want size) {
	c.t.Helper()
	if got := c.view(id, size{}); got != want {
		c.t.Fatalf("session %s: viewer reported %v, want %v", id, got, want)
	}
}

// view is a minimal RFB 3.8 client. Attach over the actual helper's stdin and
// stdout, get pixels, optionally resize the display, then disconnect. Reading
// the size on the next attach tests isolation without a host X server or any
// test-only tools in the image.
func (c instance) view(id string, resize size) size {
	t := c.t
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := c.command(ctx, "desk", desktop.AttachArgs(id))
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("detach %s: %v: %s", id, err, &stderr)
		}
	}()
	read := func(n int) []byte {
		t.Helper()
		buf := make([]byte, n)
		if _, err := io.ReadFull(out, buf); err != nil {
			t.Fatalf("session %s: read %d RFB bytes: %v", id, n, err)
		}
		return buf
	}
	send := func(b []byte) {
		t.Helper()
		if _, err := in.Write(b); err != nil {
			t.Fatalf("session %s: send RFB message: %v", id, err)
		}
	}
	u16 := binary.BigEndian.Uint16
	u32 := binary.BigEndian.Uint32
	if version := string(read(12)); version != "RFB 003.008\n" {
		t.Fatalf("unexpected RFB version %q", version)
	}
	send([]byte("RFB 003.008\n"))
	if types := read(int(read(1)[0])); !bytes.Contains(types, []byte{1}) {
		t.Fatalf("unexpected RFB security types %v", types)
	}
	send([]byte{1})
	if status := u32(read(4)); status != 0 {
		t.Fatalf("RFB security handshake failed: %d", status)
	}
	send([]byte{1}) // shared ClientInit
	header := read(24)
	current := size{u16(header), u16(header[2:])}
	if current.width < 64 || current.height < 64 || header[4] != 32 || u32(header[20:]) > 4096 {
		t.Fatalf("invalid RFB ServerInit %v", header)
	}
	read(int(u32(header[20:])))

	// Request raw pixels and the ExtendedDesktopSize (-308) extension.
	send([]byte{2, 0, 0, 2, 0, 0, 0, 0, 0xff, 0xff, 0xfe, 0xcc})
	request := []byte{3, 0, 0, 0, 0, 0, 0, 64, 0, 64}
	send(request)
	var screen []byte
	var pixels, sent, resized bool
	for !pixels || resize != (size{}) && !resized {
		switch msg := read(1)[0]; msg {
		case 2: // Bell
			continue
		case 3: // ServerCutText
			if n := u32(read(7)[3:]); n <= 1<<20 {
				read(int(n))
				continue
			}
			t.Fatal("oversized clipboard")
		case 0: // FramebufferUpdate
		default:
			t.Fatalf("unexpected RFB message %d", msg)
		}
		for n := u16(read(3)[1:]); n > 0; n-- {
			rect := read(12)
			w, h := u16(rect[4:]), u16(rect[6:])
			switch encoding := int32(u32(rect[8:])); encoding {
			case 0:
				if w == 0 || h == 0 || w > 64 || h > 64 {
					t.Fatalf("unexpected raw rectangle %dx%d", w, h)
				}
				read(4 * int(w) * int(h))
				pixels = true
			case -308:
				if count := read(4)[0]; count != 1 {
					t.Fatalf("unexpected screen count %d", count)
				}
				screen = read(16)
				if u16(rect) == 1 { // Client-initiated resize response.
					if u16(rect[2:]) == 1 { // Resize prohibited by the server.
						return current
					}
					if u16(rect[2:]) != 0 || (size{w, h}) != resize {
						t.Fatalf("resize to %v failed: %v", resize, rect)
					}
					current = resize
					resized = true
				}
			default:
				t.Fatalf("unexpected RFB encoding %d", encoding)
			}
		}
		if pixels && screen != nil && resize != (size{}) && !sent {
			msg := []byte{251, 0, 0, 0, 0, 0, 1, 0}
			binary.BigEndian.PutUint16(msg[2:], resize.width)
			binary.BigEndian.PutUint16(msg[4:], resize.height)
			copy(screen[8:12], msg[2:6]) // Preserve screen ID and flags.
			send(append(msg, screen...))
			sent = true
		}
		// TigerVNC waits for a request before reporting the resize result.
		if !pixels || sent && !resized {
			request[1] = 1 // Incremental, to avoid another layout report.
			send(request)
		}
	}
	return current
}
