package desktop_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

type size struct {
	width, height uint16
}

func (c instance) checkSize(s desktop.Session, want size) {
	c.t.Helper()
	if got := c.view(s); got != want {
		c.t.Fatalf("session %s: viewer reported %v, want %v", s.Name, got, want)
	}
	c.checkGuestSize(s, want)
}

// A guest application, including wl-paste's temporary window, may need
// keyboard focus. Dismiss GNOME's startup overview as a user would.
func (c instance) focusDesktop(s desktop.Session) size {
	c.t.Helper()
	return c.withViewer(s, func(send func([]byte)) {
		if s.Environment == "gnome" {
			sendKey(send, 0xff1b) // Escape
		}
	})
}

func sendKey(send func([]byte), keysym uint16) {
	for _, down := range []byte{1, 0} {
		send([]byte{4, down, 0, 0, 0, 0, byte(keysym >> 8), byte(keysym)})
	}
}

// view is a minimal RFB 3.8 client. Attach over the actual helper's stdin and
// stdout, get pixels, optionally resize the display, then disconnect.
func (c instance) view(s desktop.Session, resizes ...size) size {
	c.t.Helper()
	return c.withViewer(s, nil, resizes...)
}

func (c instance) withViewer(s desktop.Session, interact func(send func([]byte)), resizes ...size) size {
	t := c.t
	t.Helper()
	id := s.ID
	out, in, closeStream := c.stream(desktop.AttachArgs(id), 15*time.Second+time.Duration(len(resizes))*10*time.Second)
	defer closeStream()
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
	var pixels, pending bool
	for !pixels || len(resizes) != 0 {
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
					if !pending {
						t.Fatal("unexpected RFB resize response")
					}
					if u16(rect[2:]) != 0 || (size{w, h}) != resizes[0] {
						t.Fatalf("resize to %v failed: %v", resizes[0], rect)
					}
					current, resizes, pending = resizes[0], resizes[1:], false
					c.checkGuestSize(s, current)
				}
			default:
				t.Fatalf("unexpected RFB encoding %d", encoding)
			}
		}
		if pixels && screen != nil && len(resizes) != 0 && !pending {
			resize := resizes[0]
			msg := []byte{251, 0, 0, 0, 0, 0, 1, 0}
			binary.BigEndian.PutUint16(msg[2:], resize.width)
			binary.BigEndian.PutUint16(msg[4:], resize.height)
			copy(screen[8:12], msg[2:6]) // Preserve screen ID and flags.
			send(append(msg, screen...))
			pending = true
		}
		// TigerVNC waits for a request before reporting the resize result.
		if !pixels || pending {
			request[1] = 1 // Incremental, to avoid another layout report.
			send(request)
		}
	}
	if interact != nil {
		interact(send)
	}
	return current
}
