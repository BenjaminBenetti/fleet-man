package desktop_test

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

//go:embed testdata/input.py
var inputApp string

type inputState struct {
	Width, Height                          uint16
	Fullscreen, Focused, Grabbed, Captured bool
	X, Y, DX, DY, Down, Up, Wheel          int
	Drag, Key                              bool
}

// Read the events delivered to a real fullscreen application. In particular,
// X11 can deliver absolute coordinates as deltas while a game owns the mouse.
func (c instance) checkInput(s desktop.Session) {
	t := c.t
	t.Helper()
	initial := c.focusDesktop(s)
	args := guestCommand(s, `
		if [ -n "$WAYLAND_DISPLAY" ]; then
			export SDL_VIDEODRIVER=wayland
		else
			export SDL_VIDEODRIVER=x11
		fi
		exec python3 -u -c "$3"
	`)
	out, in, finish := c.stream(append(args, inputApp), time.Minute)
	defer finish()
	decoder := json.NewDecoder(out)
	poll := func(command string) inputState {
		t.Helper()
		if _, err := fmt.Fprintln(in, command); err != nil {
			t.Fatal(err)
		}
		var state inputState
		if err := decoder.Decode(&state); err != nil {
			t.Fatalf("SDL2 input client: %v", err)
		}
		return state
	}
	await := func(what string, match func(inputState) bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for {
			state := poll("")
			if match(state) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: waiting for %s, observed %+v", s.Name, what, state)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// Keep the same application and grab across a resize and viewer reconnect.
	for i, panel := range []size{initial, {1219, 779}} {
		var resizes []size
		if i == 1 {
			resizes = []size{panel}
		}
		c.withViewer(s, func(send func([]byte)) {
			await("focused fullscreen", func(v inputState) bool {
				return v.Fullscreen && v.Focused && v.Width == panel.width && v.Height == panel.height
			})
			pointer := func(button byte, x, y uint16) {
				send([]byte{5, button, byte(x >> 8), byte(x), byte(y >> 8), byte(y)})
			}
			if i == 0 {
				await("absolute motion", func(v inputState) bool {
					if v.X == 400 && v.Y == 300 {
						return true
					}
					// A compositor may still be animating the app into fullscreen.
					pointer(0, 401, 300)
					pointer(0, 400, 300)
					return false
				})
				poll("grab")
			}
			await("mouse capture", func(v inputState) bool { return v.Grabbed && v.Captured })
			c.pointerStream(s, func(relative pointerSend) {
				poll("reset")
				relative(0, 0, 1)
				await("press", func(v inputState) bool { return v.Down&1 != 0 })
				for _, delta := range [][2]int{{13, 9}, {-19, 0}, {0, -7}} {
					poll("reset")
					relative(delta[0], delta[1], 1)
					await(fmt.Sprintf("relative drag %v", delta), func(v inputState) bool {
						return v.Drag && v.DX == delta[0] && v.DY == delta[1]
					})
				}
				poll("reset")
				// Observe each step across the screen edge independently
				// of any input event coalescing by the desktop.
				for step := 1; step <= 6; step++ {
					relative(256, 0, 1)
					await("drag beyond the screen edge", func(v inputState) bool {
						return v.Drag && v.DX == step*256 && v.DY == 0
					})
				}
				poll("reset")
				for _, mask := range []uint16{3, 1, 5, 1, 9, 1} {
					relative(0, 0, mask)
				}
				await("captured buttons and wheel without motion", func(v inputState) bool {
					return v.Down == 6 && v.Up == 6 && v.Wheel == 1 && v.DX == 0 && v.DY == 0
				})
				// Stop with the left button still held. The helper must release it.
			})
			await("button release on stop", func(v inputState) bool { return v.Up&1 != 0 })
			if i == 1 {
				poll("release")
				await("release grab", func(v inputState) bool { return !v.Grabbed && !v.Captured })
				for _, button := range []byte{1, 0, 2, 0, 4, 0} {
					pointer(button, 517, 393)
				}
				if s.Environment == "hyprland" {
					// The nested compositor needs discrete wheel events directly.
					c.pointerStream(s, func(relative pointerSend) {
						relative(0, 0, 8)
						relative(0, 0, 0)
					})
				} else {
					pointer(8, 517, 393)
					pointer(0, 517, 393)
				}
				sendKey(send, 'b')
				await("normal input after release", func(v inputState) bool {
					return v.X == 517 && v.Y == 393 && v.Down&7 == 7 && v.Up&7 == 7 && v.Wheel == 1 && v.Key
				})
			}
		}, resizes...)
	}
}

type pointerSend func(dx, dy int, buttons uint16)

func (c instance) pointerStream(s desktop.Session, interact func(pointerSend)) {
	t := c.t
	t.Helper()
	ready, moves, closePointer := c.stream(desktop.PointerArgs(s.ID), 15*time.Second)
	defer closePointer()
	var ack [1]byte
	if _, err := io.ReadFull(ready, ack[:]); err != nil || ack[0] != 1 {
		t.Fatalf("pointer helper readiness %x: %v", ack, err)
	}
	relative := func(dx, dy int, buttons uint16) {
		frame := binary.BigEndian.AppendUint16(nil, uint16(dx))
		frame = binary.BigEndian.AppendUint16(frame, uint16(dy))
		frame = binary.BigEndian.AppendUint16(frame, buttons)
		if _, err := moves.Write(frame); err != nil {
			t.Fatal(err)
		}
	}
	interact(relative)
	relative(0, 0, 0xffff)
}
