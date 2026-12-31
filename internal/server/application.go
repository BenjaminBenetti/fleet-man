package server

import (
	"context"
	"errors"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *service) WatchApplication(req *fleetgrpc.WatchApplicationRequest, stream fleetgrpc.FleetService_WatchApplicationServer) error {
	key := applicationKey{req.GetFleet(), req.GetInstance()}
	inst, err := resolveServerInstance(key.fleet, key.instance)
	if err != nil {
		return err
	}
	if len(req.Contexts) > 64 {
		return status.Error(codes.InvalidArgument, "Too many cluster contexts.")
	}
	for _, c := range req.Contexts {
		if c == "" || len(c) > 1024 || strings.ContainsRune(c, 0) {
			return status.Error(codes.InvalidArgument, "Invalid cluster context.")
		}
	}
	v, err := s.applications.join(s.bgCtx, key, inst, req.Contexts, true)
	if err != nil {
		return err
	}
	defer v.leave()
	var last *appview.View
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-v.w.ctx.Done():
			return nil
		case <-v.wake:
			s.applications.mu.Lock()
			next := v.w.view
			s.applications.mu.Unlock()
			for _, f := range next.Frames(last) {
				if err := stream.Send(f); err != nil {
					return err
				}
			}
			last = next
		}
	}
}

func (s *service) ApplicationAction(ctx context.Context, req *fleetgrpc.ApplicationActionRequest) (*fleetgrpc.ApplicationActionReply, error) {
	switch req.GetAction() {
	case "set-kind":
		if err := s.setApplicationKind(ctx, req); err != nil {
			return nil, err
		}
		return &fleetgrpc.ApplicationActionReply{}, nil
	case "start", "stop", "restart", "start-file", "forget", "start-cluster":
	default:
		return nil, status.Error(codes.InvalidArgument, "Unknown application action.")
	}
	err := s.applicationCall(ctx, applicationKey{req.Fleet, req.Instance}, appview.Command{
		Op: "action", Action: req.Action, Target: req.Target, ActionToken: req.ActionToken,
	}, nil)
	if err != nil {
		return nil, err
	}
	return &fleetgrpc.ApplicationActionReply{}, nil
}

func (s *service) ApplicationLogs(req *fleetgrpc.ApplicationLogsRequest, stream fleetgrpc.FleetService_ApplicationLogsServer) error {
	return s.applicationCall(stream.Context(), applicationKey{req.GetFleet(), req.GetInstance()}, appview.Command{
		Op: "logs", Target: req.GetNode(), Tail: req.GetTail(), Follow: req.GetFollow(),
	}, func(e appview.Event) error { return stream.Send(e.Logs) })
}

func (s *service) ApplicationForward(req *fleetgrpc.ApplicationForwardRequest, stream fleetgrpc.FleetService_ApplicationForwardServer) error {
	return s.applicationCall(stream.Context(), applicationKey{req.GetFleet(), req.GetInstance()}, appview.Command{
		Op: "forward", Target: req.GetNode(), Port: req.GetPort(), ActionToken: req.GetActionToken(),
	}, func(e appview.Event) error { return stream.Send(e.Forward) })
}

type applicationCall struct {
	events  chan appview.Event
	op      string
	opened  bool
	dropped uint32
}

// Only route a currently advertised handle in a running watch. No RPC
// accepts arbitrary Docker ids, file names, addresses or shell commands.
func (s *service) applicationCall(ctx context.Context, key applicationKey, cmd appview.Command, send func(appview.Event) error) error {
	inst, err := resolveServerInstance(key.fleet, key.instance)
	if err != nil {
		return err
	}
	h := s.applications
	h.mu.Lock()
	w := h.watches[key]
	if w == nil || !w.matches(inst) || w.ctx.Err() != nil {
		h.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "Open the application panel first.")
	}
	src := w.helper
	allowed := w.view.AllowsCommand(cmd)
	if target, ok := strings.CutPrefix(cmd.Target, siblingPrefix); ok && cmd.Action != "start-file" {
		src = w.host
		allowed = allowed && w.main.Sources.Engine != "shared" && w.siblings.AllowsCommand(cmd)
		cmd.Target = target
	}
	if !allowed || src == nil || src.ctx.Err() != nil || !src.view.AllowsCommand(cmd) {
		h.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "This action is no longer available.")
	}
	call := src.registerLocked(&cmd)
	h.mu.Unlock()
	return src.runCall(ctx, cmd, call, send)
}

// The daemon resolved this address from the shared project network. Chain
// the helper's listener to the host request so losing either end closes it.
func (w *applicationWatch) forwardSibling(ctx context.Context, addr string, ready func(uint32)) error {
	w.hub.mu.Lock()
	src := w.helper
	if src == nil || src.ctx.Err() != nil || w.main.Sources.Engine == "shared" || w.main.Sources.Helper != "ready" {
		w.hub.mu.Unlock()
		return errors.New("the application helper disconnected")
	}
	cmd := appview.Command{Op: "forward", Peer: addr}
	call := src.registerLocked(&cmd)
	w.hub.mu.Unlock()
	err := src.runCall(ctx, cmd, call, func(e appview.Event) error {
		ready(e.Forward.Port)
		return nil
	})
	// The sibling observer sends this text back through the outer RPC.
	if st, ok := status.FromError(err); ok && st != nil {
		return errors.New(st.Message())
	}
	return err
}

func (src *applicationSource) registerLocked(cmd *appview.Command) *applicationCall {
	if len(src.calls) >= appview.MaxRequests || cmd.Op != "action" && len(src.calls) >= appview.MaxLogStreams {
		return nil
	}
	call := &applicationCall{events: make(chan appview.Event, 9), op: cmd.Op}
	src.seq++
	cmd.ID = src.seq
	src.calls[cmd.ID] = call
	return call
}

func (src *applicationSource) runCall(ctx context.Context, cmd appview.Command, call *applicationCall, send func(appview.Event) error) error {
	if call == nil {
		return status.Error(codes.ResourceExhausted, "Too many application requests.")
	}
	defer src.release(cmd.ID)

	select {
	case src.commands <- cmd:
	case <-ctx.Done():
		return ctx.Err()
	case <-src.ctx.Done():
		return applicationDisconnected()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-src.ctx.Done():
			return applicationDisconnected()
		case e := <-call.events:
			if cmd.Op == "logs" && e.Logs != nil || cmd.Op == "forward" && e.Forward != nil {
				if src.host && e.Logs != nil {
					for _, line := range e.Logs.Lines {
						line.Node = siblingPrefix + line.Node
					}
				}
				if err := send(e); err != nil {
					return err
				}
			}
			if e.Done {
				if e.Error != "" {
					return status.Error(codes.FailedPrecondition, e.Error)
				}
				return nil
			}
		}
	}
}

func applicationDisconnected() error {
	return status.Error(codes.Unavailable, "The application helper disconnected.")
}

func (s *applicationSource) release(id uint64) {
	h := s.w.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.calls[id] != nil {
		delete(s.calls, id)
		select {
		case s.commands <- appview.Command{Op: "cancel", ID: id}:
		default:
			// A stalled writer must not leave remote follows behind.
			s.cancel()
		}
	}
}

// Never block a map or a second follow on a slow log reader. Keep one
// slot for completion, including the count lost at the end of a tail.
func (s *applicationSource) deliver(e appview.Event) {
	s.w.hub.mu.Lock()
	defer s.w.hub.mu.Unlock()
	c := s.calls[e.ID]
	if c == nil {
		return
	}
	if e.Done {
		delete(s.calls, e.ID)
	} else if c.op == "forward" {
		if c.opened || e.Forward.GetPort() == 0 || e.Forward.Port > 65535 {
			return
		}
		c.opened = true
	} else if c.op != "logs" || e.Logs == nil {
		return
	} else if len(c.events) == cap(c.events)-1 {
		c.dropped += uint32(len(e.Logs.Lines)) + e.Logs.Dropped
		return
	}
	if c.dropped > 0 {
		if e.Logs == nil {
			e.Logs = &fleetgrpc.ApplicationLogsReply{}
		}
		e.Logs.Dropped += c.dropped
		c.dropped = 0
	}
	c.events <- e
}
