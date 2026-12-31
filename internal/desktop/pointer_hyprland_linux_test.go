package desktop

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestHyprlandPointerOwnership(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pointer.sock")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener, err := privateListener(dir, "pointer.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("pointer socket permissions %v, %v", info, err)
	}
	var devices []*recordingPointer
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveHyprlandPointers(ctx, listener, func() (pointerDevice, error) {
			p := &recordingPointer{}
			switch len(devices) {
			case 0:
				p.fail = "move 13 9"
			case 1:
				p.fail = "button 2 false"
			}
			devices = append(devices, p)
			return p, nil
		})
	}()
	first, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_ = first.SetDeadline(time.Now().Add(5 * time.Second))
	var ready [1]byte
	if _, err := io.ReadFull(first, ready[:]); err != nil || ready[0] != 1 {
		t.Fatalf("first capture %x, %v", ready, err)
	}
	if err := relayHyprlandPointer(ctx, path, bytes.NewReader(nil), io.Discard); err == nil {
		t.Fatal("second viewer took the same device")
	}
	if _, err := first.Write([]byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 255, 255}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, first); err != nil {
		t.Fatal(err)
	}
	for _, stream := range [][]byte{
		{0, 1, 0, 0, 0, 0, 0}, // incomplete viewer frame keeps the device
		{0, 13, 0, 9, 0, 0},   // device write fails
		{0, 0, 0, 0, 0, 2},    // device fails during cleanup
		{0, 0, 0, 0, 0, 4},
	} {
		var out bytes.Buffer
		if err := relayHyprlandPointer(ctx, path, bytes.NewReader(stream), &out); err != nil || out.String() != "\x01" {
			t.Fatalf("relay %x: %x, %v", stream, out.Bytes(), err)
		}
	}
	_ = listener.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("pointer owner did not stop")
	}
	want := [][]string{
		{"button 1 true", "button 1 false", "move 1 0", "move 13 9", "close"},
		{"button 2 true", "button 2 false", "close"},
		{"button 3 true", "button 3 false", "close"},
	}
	if len(devices) != len(want) {
		t.Fatalf("created %d devices, want %d", len(devices), len(want))
	}
	for i, events := range want {
		if !slices.Equal(devices[i].events, events) {
			t.Errorf("device %d events %v, want %v", i, devices[i].events, events)
		}
	}
}
