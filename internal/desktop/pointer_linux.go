package desktop

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// An RFB pointer event always contains an absolute position, even for a
// click. A locked pointer must send both movement and buttons directly
// to the guest display so clicking does not also turn the camera.
type pointerDevice interface {
	Move(dx, dy int16) error
	Button(button byte, down bool) error
	Close() error
}

// X button numbers 4–7 are scroll events. Wayland uses separate axes.
func pointerButtonCode(button byte) uint32 {
	return [10]uint32{1: 0x110, 2: 0x112, 3: 0x111, 8: 0x113, 9: 0x114}[button]
}

func servePointer(ctx context.Context, base, id string, in io.Reader, out io.Writer) error {
	s, err := liveSession(base, id)
	if err != nil {
		return err
	}
	dir := filepath.Join(base, id)
	if s.Environment == "hyprland" {
		path := filepath.Join(dir, "pointer.sock")
		// Older supervisors do not retain a pointer across reconnects.
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return relayHyprlandPointer(ctx, path, in, out)
		}
	}
	// Trust the launcher's marker. An X11 application can create its own
	// nested compositor on wayland-0. Older Mutter devkits predate the marker.
	var device pointerDevice
	run := filepath.Join(dir, "run")
	wayland := displayFile(filepath.Join(run, "fleet-wayland-clipboard"), 0) != nil
	switch {
	case s.Environment == "gnome" && (wayland || displayFile(filepath.Join(run, "devkit"), os.ModeDir) != nil):
		device, err = newGNOMEPointer(ctx, dir)
	case s.Environment == "hyprland" || (s.Environment == "kde" && wayland):
		device, err = newWaylandPointer(ctx, dir, s.Environment)
	default:
		device, err = newXPointer(ctx, dir)
	}
	if err != nil {
		return err
	}
	return pointerLoop(ctx, device, in, out)
}

type pointerFrame struct {
	dx, dy int16
	mask   uint16
}

// Each six-byte frame carries signed relative movement and the current
// button mask in network order. Frames can be split or batched by Exec.
func readPointer(r io.Reader) (pointerFrame, error) {
	var b [6]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return pointerFrame{}, err
	}
	return pointerFrame{
		dx:   int16(binary.BigEndian.Uint16(b[:2])),
		dy:   int16(binary.BigEndian.Uint16(b[2:4])),
		mask: binary.BigEndian.Uint16(b[4:]),
	}, nil
}

func pointerLoop(ctx context.Context, device pointerDevice, in io.Reader, out io.Writer) error {
	defer device.Close()
	if _, err := out.Write([]byte{1}); err != nil {
		return err
	}
	var held uint16
	setButtons := func(mask uint16) error {
		for button := byte(1); button <= 9; button++ {
			bit := uint16(1 << (button - 1))
			if (held^mask)&bit != 0 {
				if err := device.Button(button, mask&bit != 0); err != nil {
					return err
				}
				held ^= bit
			}
		}
		return nil
	}
	// Try every outstanding release even if a previous one failed.
	defer func() {
		for button := byte(1); button <= 9; button++ {
			if held&(1<<(button-1)) != 0 {
				_ = device.Button(button, false)
			}
		}
	}()

	// Some remote backends leave stdin open after the viewer has gone.
	// A connected viewer sends the current mask even while stationary.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type input struct {
		pointerFrame
		err error
	}
	frames := make(chan input)
	go func() {
		r := bufio.NewReader(in)
		for {
			frame, err := readPointer(r)
			select {
			case frames <- input{frame, err}:
			case <-ctx.Done():
				return
			}
			if err != nil || frame.mask > 0x1ff {
				return
			}
		}
	}()
	idle := time.NewTimer(30 * time.Second)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idle.C:
			return errors.New("mouse capture timed out")
		case f := <-frames:
			if f.err == io.EOF || f.mask == 0xffff {
				return nil
			}
			if f.err != nil {
				return f.err
			}
			if f.mask > 0x1ff {
				return errors.New("invalid mouse button mask")
			}
			idle.Reset(30 * time.Second)
			if f.dx != 0 || f.dy != 0 {
				if err := device.Move(f.dx, f.dy); err != nil {
					return err
				}
			}
			if err := setButtons(f.mask); err != nil {
				return err
			}
		}
	}
}
