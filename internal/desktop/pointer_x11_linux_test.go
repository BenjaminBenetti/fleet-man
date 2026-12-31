package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func xPointerFixture(t *testing.T) (string, *net.UnixListener) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{
		"display": ":71", "Xauthority": xauthorityHeader + "0123456789abcdef",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, ".X71"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	return dir, listener
}

func TestXPointerRelativeInput(t *testing.T) {
	t.Setenv("DISPLAY", ":99")
	t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "not-our-cookie"))
	testXPointerInput(t, false)
}

func TestXPointerBlockedInput(t *testing.T) {
	t.Parallel()
	testXPointerInput(t, true)
}

func testXPointerInput(t *testing.T, stall bool) {
	t.Helper()
	dir, listener := xPointerFixture(t)
	finished := make(chan error, 1)
	go func() {
		p, err := newXPointer(t.Context(), dir)
		if err == nil {
			defer p.Close()
			err = p.Button(1, true)
			if err == nil {
				err = p.Move(-247, 31)
			}
			if err == nil {
				err = p.Button(1, false)
			}
		}
		finished <- err
	}()

	// A minimal X server lets this test verify authentication and the
	// exact wire events without a local display, Xvnc, or GUI libraries.
	c, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	read := func(n int) []byte {
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	send := func(reply []byte) {
		if _, err := c.Write(reply); err != nil {
			t.Fatal(err)
		}
	}
	if hello := read(48); string(hello[12:30]) != "MIT-MAGIC-COOKIE-1" || string(hello[32:]) != "0123456789abcdef" {
		t.Fatal("wrong X authentication")
	}
	setup := [40]byte{0: 1, 2: 11, 6: 8, 14: 1, 16: 255, 17: 255}
	send(setup[:])
	if query := read(16); query[0] != 98 || string(query[8:13]) != "XTEST" {
		t.Fatalf("unexpected extension query: %x", query)
	}
	const opcode = 131
	extension := [32]byte{0: 1, 2: 1, 8: 1, 9: opcode}
	send(extension[:])
	// MotionNotify detail 1 means relative. Button events must not inject
	// an extra absolute motion while the guest has grabbed the pointer.
	for i, want := range []struct {
		event, detail byte
		x, y          int16
	}{{4, 1, 0, 0}, {6, 1, -247, 31}, {5, 1, 0, 0}} {
		packet := read(36)
		if !bytes.Equal(packet[:6], []byte{opcode, 2, 9, 0, want.event, want.detail}) ||
			int16(binary.LittleEndian.Uint16(packet[24:])) != want.x ||
			int16(binary.LittleEndian.Uint16(packet[26:])) != want.y {
			t.Fatalf("unexpected XTEST input: %x", packet)
		}
		if flush := read(4); flush[0] != 43 {
			t.Fatalf("expected GetInputFocus synchronization, got %x", flush)
		}
		if stall && i == 1 {
			// Complete the press, then withhold the motion acknowledgment.
			select {
			case err := <-finished:
				if err == nil {
					t.Fatal("accepted motion without an X server reply")
				}
			case <-time.After(xPointerTimeout + time.Second):
				t.Fatal("blocked indefinitely on grabbed X server")
			}
			return
		}
		if !stall && i == 1 {
			// Exceed XGB's event buffer with broadcast MappingNotify
			// events before acknowledging the motion.
			mapping := [32]byte{0: 34, 2: 4, 4: 1}
			send(bytes.Repeat(mapping[:], 5001))
		}
		reply := [32]byte{0: 1, 2: byte(3 + 2*i)}
		send(reply[:])
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	// xgb synchronizes once more before closing its socket.
	read(4)
	reply := [32]byte{0: 1, 2: 8}
	send(reply[:])
	if _, err := c.Read(reply[:]); err != io.EOF {
		t.Fatalf("X connection was not closed: %v", err)
	}
}

func TestXPointerCancellation(t *testing.T) {
	dir, listener := xPointerFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := newXPointer(ctx, dir)
		done <- err
	}()
	c, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("connected after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked on X handshake after cancellation")
	}
}

func TestXPointerRejectsForeignSocket(t *testing.T) {
	dir, _ := xPointerFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "display"), []byte(":72"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, ".X71"), filepath.Join(dir, ".X72")); err != nil {
		t.Fatal(err)
	}
	if _, err := newXPointer(t.Context(), dir); err == nil {
		t.Fatal("accepted symlink to another X display")
	}
}

func TestXPointerMountedSocket(t *testing.T) {
	for _, prefix := range []string{"", "@"} {
		testXPointerPublicSocket(t, prefix)
	}
}

func testXPointerPublicSocket(t *testing.T, prefix string) {
	t.Helper()
	sid, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	dir, tmp := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(tmp, ".X11-unix"), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", prefix+filepath.Join(tmp, ".X11-unix", "X3"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	lock := filepath.Join(dir, ".X3-lock")
	public := filepath.Join(tmp, ".X3-lock")
	if err := os.WriteFile(lock, []byte(strconv.Itoa(sid+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(lock, public); err != nil {
		t.Fatal(err)
	}
	if _, err := dialXPointer(t.Context(), dir, tmp, "X3"); err == nil {
		t.Fatal("allowed input to another Linux session")
	}
	if err := os.WriteFile(lock, []byte(strconv.Itoa(sid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if sid > 1 {
		c, err := dialXPointer(t.Context(), dir, tmp, "X3")
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	if err := os.Remove(public); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(public, []byte(strconv.Itoa(sid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dialXPointer(t.Context(), dir, tmp, "X3"); err == nil {
		t.Fatal("accepted replaced display lock")
	}
}
