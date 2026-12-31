package tap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"reflect"
	"testing"
	"testing/synctest"
)

func TestWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var sink bytes.Buffer
		win := NewWindow(ctx, &sink)
		done := make(chan error, 1)
		go func() {
			_, err := win.Write(make([]byte, 4*windowSize))
			done <- err
		}()
		synctest.Wait()
		if sink.Len() != windowSize {
			t.Fatalf("sent %d unacknowledged bytes", sink.Len())
		}
		win.Ack(32768)
		synctest.Wait()
		if sink.Len() != windowSize+32768 {
			t.Fatalf("after ack sent %d", sink.Len())
		}
		cancel()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("lease did not break blocked write")
		}
	})
}

func TestRecord(t *testing.T) {
	in, out := io.Pipe()
	defer in.Close()
	w := NewWindow(t.Context(), out)
	counter := NewCounter(in)
	go func() {
		for {
			select {
			case <-t.Context().Done():
				return
			case n := <-counter.Acks:
				w.Ack(n)
			}
		}
	}()
	rec := &Record{Source: netip.MustParseAddr("10.0.1.1"), Destination: netip.MustParseAddrPort("[fd00::1]:4317"), Body: bytes.Repeat([]byte{1, 2, 0, 10}, 1<<20)}
	go func() { out.CloseWithError(Write(w, rec)) }()
	if got, err := Read(counter); err != nil || !reflect.DeepEqual(got, rec) {
		t.Fatalf("binary record lost: %v", err)
	}
	if _, err := Read(bytes.NewReader(bytes.Repeat([]byte{255}, 8))); err == nil {
		t.Fatal("trusted length")
	}
}
