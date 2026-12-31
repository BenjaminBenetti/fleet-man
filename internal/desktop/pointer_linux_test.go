package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type recordingPointer struct {
	events []string
	fail   string
}

func (p *recordingPointer) record(event string) error {
	p.events = append(p.events, event)
	if event == p.fail {
		return errors.New("input device unavailable")
	}
	return nil
}

func (p *recordingPointer) Move(dx, dy int16) error {
	return p.record(fmt.Sprintf("move %d %d", dx, dy))
}
func (p *recordingPointer) Button(button byte, down bool) error {
	return p.record(fmt.Sprintf("button %d %t", button, down))
}
func (p *recordingPointer) Close() error { return p.record("close") }

func TestPointerFrames(t *testing.T) {
	input := []byte{
		0, 0, 0, 0, 1, 1, // left + forward
		0, 0, 0, 0, 1, 1, // keepalive
		0x80, 0, 0x7f, 0xff, 1, 1,
		0, 17, 0xff, 0xfe, 0, 1,
		0, 0, 0, 0, 0xff, 0xff, // stop before EOF
		0, 9, 0, 9, 0, 0,
	}
	want := []string{"button 1 true", "button 9 true", "move -32768 32767", "move 17 -2", "button 9 false", "button 1 false", "close"}
	for _, r := range []io.Reader{bytes.NewReader(input), iotest.OneByteReader(bytes.NewReader(input))} {
		var device recordingPointer
		var out bytes.Buffer
		if err := pointerLoop(t.Context(), &device, r, &out); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), []byte{1}) || !slices.Equal(device.events, want) {
			t.Fatalf("ready %x, events %v", out.Bytes(), device.events)
		}
	}
}

func TestPointerReleaseOnDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name string
		tail []byte
		fail string
	}{
		{"eof", nil, ""},
		{"incomplete", []byte{0, 0, 1}, ""},
		{"invalid mask", []byte{1, 1, 1, 1, 2, 0}, ""},
		{"input error", []byte{0, 1, 0, 0, 0, 5}, "move 1 0"},
		{"release error", nil, "button 1 false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := append([]byte{0, 0, 0, 0, 0, 5}, tc.tail...)
			device := &recordingPointer{fail: tc.fail}
			err := pointerLoop(t.Context(), device, bytes.NewReader(data), io.Discard)
			if (err != nil) != (len(tc.tail) > 0) {
				t.Fatalf("unexpected return: %v", err)
			}
			want := []string{"button 1 true", "button 3 true"}
			if tc.name == "input error" {
				want = append(want, tc.fail)
			}
			want = append(want, "button 1 false", "button 3 false", "close")
			if !slices.Equal(device.events, want) {
				t.Errorf("events %v, want %v", device.events, want)
			}
		})
	}
}

func TestIdlePointer(t *testing.T) {
	for _, name := range []string{"timeout", "canceled"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, w := io.Pipe()
				defer r.Close()
				defer w.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var device recordingPointer
				done := make(chan error, 1)
				go func() { done <- pointerLoop(ctx, &device, r, io.Discard) }()
				for range 4 {
					if _, err := w.Write([]byte{0, 0, 0, 0, 0, 2}); err != nil {
						t.Fatal(err)
					}
					time.Sleep(10 * time.Second)
				}
				select {
				case err := <-done:
					t.Fatalf("timed out despite keepalives: %v", err)
				default:
				}
				if name == "canceled" {
					cancel()
					if err := <-done; !errors.Is(err, context.Canceled) {
						t.Fatalf("cancel: %v", err)
					}
				} else if err := <-done; err == nil || !strings.Contains(err.Error(), "timed out") {
					t.Fatalf("timeout: %v", err)
				}
				if !slices.Equal(device.events, []string{"button 2 true", "button 2 false", "close"}) {
					t.Errorf("events %v", device.events)
				}
			})
		})
	}
}

func TestPointerRequiresLiveSession(t *testing.T) {
	for _, id := range []string{"../bad", testDesktopID()} {
		var out bytes.Buffer
		base := filepath.Join(t.TempDir(), "desktops")
		err := runHelper(t.Context(), base, []string{"pointer", id}, strings.NewReader(""), &out)
		if err == nil || out.Len() != 0 || (ValidID(id) && !errors.Is(err, errMissing)) {
			t.Fatalf("pointer %q: %v, output %x", id, err, out.Bytes())
		}
	}
}
