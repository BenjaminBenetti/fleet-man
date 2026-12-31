package desktop

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"
)

type clipboardOffer interface {
	Changed() bool
	Close()
}

// Xvnc normally sends an RFB notice on a new selection. A nested compositor
// may keep it local. Observe ownership only between the reads for one Ctrl+C.
func watchClipboardOffer(ctx context.Context, dir, environment string) clipboardOffer {
	if displayFile(filepath.Join(dir, "run", "fleet-wayland-clipboard"), 0) == nil {
		return nil
	}
	switch environment {
	case "gnome":
		if offer := watchGNOMESelection(ctx, dir); offer != nil {
			return offer
		}
	case "kde", "hyprland":
		if offer := watchWaylandSelection(ctx, dir, environment); offer != nil {
			return offer
		}
	}
	return nil
}

// Keep the exec warm for repeated shortcuts. Do not read the desktop's
// selection until asked, and recheck the live session on every request.
func serveClipboard(ctx context.Context, base, id string, in io.Reader, out io.Writer) error {
	if _, err := out.Write((ClipboardFrame{Code: ClipboardHello}).Encode()); err != nil {
		return err
	}
	dir := filepath.Join(base, id)
	var offer clipboardOffer
	var expire <-chan time.Time
	stopWatching := func() {
		if offer != nil {
			offer.Close()
		}
		offer, expire = nil, nil
	}
	defer stopWatching()

	// An SSH client or detached docker exec can leave stdin open. Wait
	// for only one request at a time, even when an offer expires mid-read.
	type result struct {
		frame ClipboardFrame
		err   error
	}
	next := make(chan result, 1)
	read := func() {
		f, err := ReadClipboardFrame(in)
		next <- result{f, err}
	}
	idle := time.NewTimer(time.Minute)
	defer idle.Stop()
	go read()
	for {
		var msg ClipboardFrame
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idle.C:
			return nil
		case <-expire:
			stopWatching()
			continue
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
		case (msg.Code == ClipboardGet || msg.Code == ClipboardBeforeCopy) && msg.Text == "":
			direction = "get"
		case msg.Code == ClipboardSet:
			direction = "set"
		default:
			return errors.New("invalid desktop clipboard command")
		}
		var text strings.Builder
		session, err := liveSession(base, id)
		changed := err == nil && msg.Code == ClipboardGet && offer != nil && offer.Changed()
		if changed || msg.Code != ClipboardGet || err != nil {
			stopWatching()
		}
		if err == nil {
			err = transferClipboard(ctx, dir, session.Environment, direction, len(msg.Text), strings.NewReader(msg.Text), &text)
		}
		reply := ClipboardFrame{Code: helperStatus(err), Text: text.String()}
		if err != nil {
			reply.Text = err.Error()
		} else if changed {
			reply.Code = ClipboardChanged
		} else if msg.Code == ClipboardBeforeCopy {
			offer = watchClipboardOffer(ctx, dir, session.Environment)
			if offer != nil {
				expire = time.After(2 * time.Second)
			}
		}
		if _, err := out.Write(reply.Encode()); err != nil {
			return err
		}
		idle.Reset(time.Minute)
		go read()
	}
}
