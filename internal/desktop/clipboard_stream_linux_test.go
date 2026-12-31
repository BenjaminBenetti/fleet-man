package desktop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

func TestClipboardFrame(t *testing.T) {
	msg := ClipboardFrame{Code: ClipboardSet, Text: strings.Repeat("🌻", MaxClipboardBytes/4)}
	got, err := ReadClipboardFrame(iotest.OneByteReader(bytes.NewReader(msg.Encode())))
	if err != nil || got != msg {
		t.Fatalf("Unicode frame changed, got %d bytes, %v", len(got.Text), err)
	}
	for _, bad := range [][]byte{
		{ClipboardSet, 0, 0, 0, 1},
		{ClipboardSet, 0, 0, 0, 2, 'x'},
		{ClipboardSet, 0, 0, 0, 1, 0xff},
		{ClipboardSet, 0, 0, 0, 1, 0},
		{ClipboardSet, 0xff, 0xff, 0xff, 0xff},
	} {
		if _, err := ReadClipboardFrame(bytes.NewReader(bad)); err == nil || err == io.EOF {
			t.Fatalf("bad clipboard frame %v: %v", bad, err)
		}
	}
}

func TestClipboardStreamConsumesFailedRequests(t *testing.T) {
	id := testDesktopID()
	var in, out bytes.Buffer
	in.Write((ClipboardFrame{Code: ClipboardSet, Text: "β\r\ntext 🙂\n"}).Encode())
	in.Write((ClipboardFrame{Code: ClipboardBeforeCopy}).Encode())
	in.Write((ClipboardFrame{Code: ClipboardGet}).Encode())
	if err := runHelper(t.Context(), filepath.Join(t.TempDir(), "sessions"), ClipboardStreamArgs(id)[2:], &in, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{ClipboardHello, ExitNotFound, ExitNotFound, ExitNotFound} {
		got, err := ReadClipboardFrame(&out)
		if err != nil || got.Code != want {
			t.Fatalf("reply %v %v, want %d", got, err, want)
		}
	}
	if out.Len() != 0 {
		t.Fatal("extra replies")
	}
}

func TestClipboardStreamIdleAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, cancelEarly := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			in, writer := io.Pipe()
			results := make(chan error, 1)
			go func() { results <- serveClipboard(ctx, "", "", in, io.Discard) }()
			synctest.Wait()
			if cancelEarly {
				cancel()
			} else {
				time.Sleep(65 * time.Second)
			}
			err := <-results
			cancel()
			writer.Close()
			if cancelEarly && !errors.Is(err, context.Canceled) || !cancelEarly && err != nil {
				t.Fatalf("cancel=%t, err=%v", cancelEarly, err)
			}
		}
	})
}
