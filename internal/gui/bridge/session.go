package bridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// writeTimeout bounds one frame to the renderer: a hung renderer must not
// hold the Watch pump for ever.
const writeTimeout = 20 * time.Second

// Session is one connected renderer.
type Session struct {
	bridge *Bridge
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex

	mu         sync.Mutex
	calls      map[uint32]*Call
	folders    *folderStream // one idle reader, checked out for the duration of files.list
	clipboards map[clipboardTarget]*clipboardSlot
}

// Call is one running method call.
type Call struct {
	ID      uint32
	Method  string
	Session *Session
	Bridge  *Bridge

	ctx    context.Context
	cancel context.CancelFunc
	in     *queue[json.RawMessage] // {id, in} frames
	data   *queue[[]byte]          // binary frames
	pid    *pidScanner             // a terminal's process, in its instance
	title  *titleScanner           // what a terminal's program calls it
}

// queue hands values from the renderer's read loop to a running stream. It
// never blocks the loop: one stuck terminal must not freeze the others.
type queue[T any] struct {
	ctx   context.Context
	out   chan T
	mu    sync.Mutex
	items []T
	busy  bool
}

func newQueue[T any](ctx context.Context) *queue[T] {
	return &queue[T]{ctx: ctx, out: make(chan T)}
}

func (q *queue[T]) put(v T) {
	if q == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = append(q.items, v)
	if !q.busy {
		q.busy = true
		go q.pump()
	}
}

func (q *queue[T]) pump() {
	for {
		q.mu.Lock()
		if len(q.items) == 0 {
			q.busy = false
			q.mu.Unlock()
			return
		}
		v := q.items[0]
		q.items = q.items[1:]
		q.mu.Unlock()
		select {
		case q.out <- v:
		case <-q.ctx.Done():
			return
		}
	}
}

// Context ends when the renderer cancels the call or disconnects.
func (c *Call) Context() context.Context { return c.ctx }

// Emit sends one stream event.
func (c *Call) Emit(v any) error {
	body, err := marshalAny(v)
	if err != nil {
		return err
	}
	return c.Session.send(serverFrame{ID: c.ID, Event: body})
}

// Write sends terminal bytes. It implements io.Writer.
func (c *Call) Write(p []byte) (int, error) {
	frame := make([]byte, 4+len(p))
	binary.BigEndian.PutUint32(frame, c.ID)
	copy(frame[4:], p)
	if err := c.Session.write(websocket.BinaryMessage, frame); err != nil {
		return 0, err
	}
	return len(p), nil
}

// bind decodes the call's parameters.
func bind(raw json.RawMessage, into any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("bad parameters: %w", err)
	}
	return nil
}

func (s *Session) write(kind int, data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return s.ws.WriteMessage(kind, data)
}

func (s *Session) send(f serverFrame) error {
	body, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return s.write(websocket.TextMessage, body)
}

// Push sends an event the renderer did not ask for.
func (s *Session) Push(name string, v any) error {
	body, err := marshalAny(v)
	if err != nil {
		return err
	}
	return s.send(serverFrame{Push: name, Data: body})
}

// run pumps the renderer's frames until it goes away.
func (s *Session) run() {
	defer s.cancel()
	for {
		kind, data, err := s.ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if len(data) < 4 {
				continue
			}
			if call := s.call(binary.BigEndian.Uint32(data)); call != nil {
				call.data.put(data[4:])
			}
			continue
		}
		var f clientFrame
		if err := json.Unmarshal(data, &f); err != nil {
			continue
		}
		s.handle(f)
	}
}

func (s *Session) call(id uint32) *Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[id]
}

func (s *Session) handle(f clientFrame) {
	switch {
	case f.Cancel:
		if call := s.call(f.ID); call != nil {
			call.cancel()
		}
	case f.In != nil:
		if call := s.call(f.ID); call != nil {
			call.in.put(f.In)
		}
	case f.Method != "":
		s.start(f)
	}
}

func (s *Session) start(f clientFrame) {
	h, ok := s.bridge.methods[f.Method]
	if !ok {
		_ = s.send(serverFrame{ID: f.ID, Error: &WireError{Code: "Unimplemented", Message: "unknown method " + f.Method}})
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	call := &Call{
		ID: f.ID, Method: f.Method, Session: s, Bridge: s.bridge,
		ctx: ctx, cancel: cancel,
	}
	if h.stream {
		call.in, call.data = newQueue[json.RawMessage](ctx), newQueue[[]byte](ctx)
	}
	s.mu.Lock()
	s.calls[f.ID] = call
	s.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.calls, f.ID)
			s.mu.Unlock()
		}()
		result, err := protect(func() (any, error) { return h.fn(call, f.Params) })
		if err != nil {
			if ctx.Err() != nil && s.ctx.Err() != nil {
				return // the renderer is gone
			}
			_ = s.send(serverFrame{ID: f.ID, Error: toWireError(err)})
			return
		}
		if h.stream {
			_ = s.send(serverFrame{ID: f.ID, End: true})
			return
		}
		body, err := marshalAny(result)
		if err != nil {
			_ = s.send(serverFrame{ID: f.ID, Error: toWireError(err)})
			return
		}
		_ = s.send(serverFrame{ID: f.ID, Result: body})
	}()
}

// protect turns a handler's panic into its error, so one bad call cannot take
// the GUI down.
func protect(fn func() (any, error)) (v any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v\n%s", r, debug.Stack())
		}
	}()
	return fn()
}
