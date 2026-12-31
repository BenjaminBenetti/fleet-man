package bridge

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
)

type clipboardTarget struct {
	instanceRef
	id  string
	gen int
}

// A devcontainer or SSH exec can cost hundreds of milliseconds. Reuse the
// transport for a burst of shortcuts, never the clipboard text. The gate
// serializes a request and its reply on this desktop only.
type clipboardSlot struct {
	gate   chan struct{}
	stream *clipboardStream
	legacy bool

	// Session.mu protects the idle timer and number of active/queued calls.
	users int
	idle  *time.Timer
}

func (s *Session) transferClipboard(ctx context.Context, svc fleetgrpc.FleetServiceClient, target clipboardTarget, direction, text string) (desktopClipboardResult, error) {
	s.mu.Lock()
	if s.clipboards == nil {
		s.clipboards = make(map[clipboardTarget]*clipboardSlot)
	}
	slot := s.clipboards[target]
	if slot == nil {
		slot = &clipboardSlot{gate: make(chan struct{}, 1)}
		s.clipboards[target] = slot
	}
	slot.users++
	if slot.idle != nil {
		slot.idle.Stop()
		slot.idle = nil
	}
	s.mu.Unlock()
	defer s.releaseClipboard(target, slot)

	select {
	case slot.gate <- struct{}{}:
		defer func() { <-slot.gate }()
	case <-ctx.Done():
		return desktopClipboardResult{}, ctx.Err()
	}
	if ctx.Err() != nil {
		return desktopClipboardResult{}, ctx.Err()
	}
	if target.gen != s.bridge.link.generation() {
		return desktopClipboardResult{}, errors.New("switched to another fleet")
	}
	if slot.stream != nil && slot.stream.client.Context().Err() != nil {
		slot.stream.cancel()
		slot.stream = nil
	}
	if !slot.legacy {
		if slot.stream == nil {
			life, cancel := context.WithCancel(s.ctx)
			slot.stream = &clipboardStream{ctx: life, cancel: cancel}
		}
		stream := slot.stream
		stop := context.AfterFunc(ctx, stream.cancel)
		reply, err := stream.request(ctx, svc, target, direction, text)
		if !stop() || err != nil || reply.Code == desktop.ExitNotFound {
			stream.cancel()
			slot.stream = nil
		}
		// Only fall back during the greeting. A dropped response must
		// never replay a paste, which might replace a newer selection.
		if !errors.Is(err, errLegacyClipboard) {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return desktopClipboardResult{}, errors.New("lost the desktop clipboard connection")
			}
			if err != nil {
				return desktopClipboardResult{}, err
			}
			return clipboardResult(reply.Code, reply.Text, direction != "set")
		}
		slot.legacy = true
	}
	if direction == "before-copy" {
		direction = "get"
	}
	return target.oneShot(ctx, svc, direction, text)
}

func (s *Session) releaseClipboard(target clipboardTarget, slot *clipboardSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot.users--
	if slot.users > 0 {
		return
	}
	if slot.stream == nil && !slot.legacy {
		delete(s.clipboards, target)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(30*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if slot.idle == timer {
			delete(s.clipboards, target)
			if slot.stream != nil {
				slot.stream.cancel()
			}
		}
	})
	slot.idle = timer
}

type clipboardStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	client fleetgrpc.FleetService_ExecClient
	left   []byte
	exit   int32
}

var errLegacyClipboard = errors.New("desktop helper only supports one-shot clipboard commands")

func (r *clipboardStream) request(ctx context.Context, svc fleetgrpc.FleetServiceClient, target clipboardTarget, direction, text string) (desktop.ClipboardFrame, error) {
	if r.client == nil {
		stream, err := svc.Exec(r.ctx)
		if err != nil {
			return desktop.ClipboardFrame{}, err
		}
		r.client = stream
		start := &fleetgrpc.ExecStart{Fleet: target.Fleet, Instance: target.Instance,
			Argv: desktop.ClipboardStreamArgs(target.id), Quiet: true}
		if err := stream.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Start{Start: start}}); err != nil {
			return desktop.ClipboardFrame{}, err
		}
		hello, err := desktop.ReadClipboardFrame(r)
		if errors.Is(err, io.EOF) && r.exit == 1 {
			// Earlier helpers reject the unknown command with status 1.
			return desktop.ClipboardFrame{}, errLegacyClipboard
		}
		if err != nil {
			return desktop.ClipboardFrame{}, err
		}
		if hello.Code != desktop.ClipboardHello || hello.Text != "" || len(r.left) != 0 {
			return desktop.ClipboardFrame{}, errors.New("invalid desktop clipboard greeting")
		}
	}
	if ctx.Err() != nil {
		return desktop.ClipboardFrame{}, ctx.Err()
	}
	msg := desktop.ClipboardFrame{Code: desktop.ClipboardGet}
	switch direction {
	case "before-copy":
		msg.Code = desktop.ClipboardBeforeCopy
	case "set":
		msg.Code, msg.Text = desktop.ClipboardSet, text
	}
	if err := r.client.Send(&fleetgrpc.ExecIn{Msg: &fleetgrpc.ExecIn_Stdin{Stdin: msg.Encode()}}); err != nil {
		return desktop.ClipboardFrame{}, err
	}
	reply, err := desktop.ReadClipboardFrame(r)
	if err == nil && len(r.left) != 0 {
		return desktop.ClipboardFrame{}, errors.New("unexpected extra desktop clipboard response")
	}
	return reply, err
}

// A single clipboard message may span several Exec stdout frames.
func (r *clipboardStream) Read(p []byte) (int, error) {
	for len(r.left) == 0 {
		frame, err := r.client.Recv()
		if err != nil {
			return 0, err
		}
		if exit := frame.GetExit(); exit != nil {
			r.exit = exit.GetCode()
			return 0, io.EOF
		}
		r.left = frame.GetStdout()
	}
	n := copy(p, r.left)
	r.left = r.left[n:]
	if len(r.left) == 0 {
		r.left = nil
	}
	return n, nil
}
