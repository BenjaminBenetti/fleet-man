package desktop

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// Keep the exec warm for repeated shortcuts. Do not read the desktop's
// selection until asked, and recheck the live session on every request.
func serveClipboard(ctx context.Context, base, id string, in io.Reader, out io.Writer) error {
	if _, err := out.Write((ClipboardFrame{Code: ClipboardHello}).Encode()); err != nil {
		return err
	}
	for {
		// An SSH client or a detached docker exec may leave stdin open.
		// Returning here also exits the standalone helper process.
		type result struct {
			frame ClipboardFrame
			err   error
		}
		next := make(chan result, 1)
		go func() {
			f, err := ReadClipboardFrame(in)
			next <- result{f, err}
		}()
		var msg ClipboardFrame
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Minute):
			return nil
		case r := <-next:
			if errors.Is(r.err, io.EOF) {
				return nil
			}
			if r.err != nil {
				return r.err
			}
			msg = r.frame
		}
		var direction string
		switch {
		case msg.Code == ClipboardGet && msg.Text == "":
			direction = "get"
		case msg.Code == ClipboardSet:
			direction = "set"
		default:
			return errors.New("invalid desktop clipboard command")
		}
		var text strings.Builder
		err := desktopClipboard(ctx, base, id, direction, len(msg.Text), strings.NewReader(msg.Text), &text)
		reply := ClipboardFrame{Code: helperStatus(err), Text: text.String()}
		if err != nil {
			reply.Text = err.Error()
		}
		if _, err := out.Write(reply.Encode()); err != nil {
			return err
		}
	}
}
