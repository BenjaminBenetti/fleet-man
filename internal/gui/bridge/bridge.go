package bridge

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/questions"
	"github.com/gorilla/websocket"
)

// Options configures a Bridge.
type Options struct {
	// Logf receives diagnostics (the GUI's log file).
	Logf func(format string, args ...any)
	// Quit asks the process to shut the GUI down.
	Quit func()
	// Relaunch asks the process to close the GUI and start the installed
	// binary's one in its place (after a self-update).
	Relaunch func()
	// Focus raises the window.
	Focus func()
	// Attached runs when a renderer connected.
	Attached func()
	// AppDir is the Electron app's folder.
	AppDir string
	// FirstRun reports that this machine had no ~/.fleet when the GUI started.
	FirstRun bool
}

// handler is one method the renderer may call.
type handler struct {
	fn     func(*Call, json.RawMessage) (any, error)
	stream bool
}

// Bridge serves renderers.
type Bridge struct {
	opts    Options
	token   string
	methods map[string]handler

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	sessions map[*Session]struct{}
	// retained is the latest push of each retained kind, replayed to a
	// renderer that connects later (a reload, a second window).
	retained map[string]any
	order    []string

	link            *link
	svc             *services
	asks            asks
	tmux            tmuxInstalls
	questionSources questions.Registry
	// terminals counts the running ones, and those whose processes are being
	// ended.
	terminals atomic.Int32
	// installing is held while deps.install runs.
	installing sync.Mutex
	// waiting is the install deps.install left for a terminal, until the
	// deps-install local command takes it.
	waitingMu sync.Mutex
	waiting   *waitingInstall
}

// New returns a Bridge. Start it with Serve.
func New(opts Options) (*Bridge, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{
		opts:            opts,
		token:           base64.RawURLEncoding.EncodeToString(raw[:]),
		methods:         map[string]handler{},
		ctx:             ctx,
		cancel:          cancel,
		sessions:        map[*Session]struct{}{},
		retained:        map[string]any{},
		questionSources: questions.Builtin(),
	}
	b.link = newLink(b)
	b.svc = newServices(b)
	b.register()
	return b, nil
}

// Token is the secret a renderer presents to connect.
func (b *Bridge) Token() string { return b.token }

// Listen opens the loopback listener renderers reach the bridge on. The port
// is reachable by every local user, so the token is the access boundary.
func (b *Bridge) Listen() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// Serve answers renderers on ln until Close.
func (b *Bridge) Serve(ln net.Listener) error {
	srv := &http.Server{Handler: b.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-b.ctx.Done()
		_ = srv.Close()
	}()
	b.link.start()
	b.svc.start()
	err := srv.Serve(ln)
	if b.ctx.Err() != nil {
		return nil
	}
	return err
}

func (b *Bridge) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", b.serveWS)
	mux.HandleFunc("GET /desktop", b.serveDesktop)
	mux.HandleFunc("POST /focus", b.serveFocus)
	mux.HandleFunc("POST /ask", b.serveAsk)
	return mux
}

// Close stops everything the bridge runs.
func (b *Bridge) Close() {
	b.svc.stop()
	b.cancel()
	for end := time.Now().Add(hangUpTimeout); b.terminals.Load() > 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	b.link.stop()
}

func (b *Bridge) logf(format string, args ...any) { b.opts.Logf(format, args...) }

// on registers a method that returns one result.
func (b *Bridge) on(name string, fn func(*Call, json.RawMessage) (any, error)) {
	b.methods[name] = handler{fn: fn}
}

// onStream registers a method that emits events until it returns.
func (b *Bridge) onStream(name string, fn func(*Call, json.RawMessage) error) {
	b.methods[name] = handler{stream: true, fn: func(c *Call, p json.RawMessage) (any, error) {
		return nil, fn(c, p)
	}}
}

func (b *Bridge) authorized(w http.ResponseWriter, r *http.Request) bool {
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(b.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// serveFocus raises the window: `fleet gui` ran again.
func (b *Bridge) serveFocus(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(w, r) {
		return
	}
	if b.opts.Focus != nil {
		b.opts.Focus()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (b *Bridge) serveWS(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(w, r) {
		return
	}
	// The origin is not checked: the token is, and the renderer's own origin is
	// a custom scheme. No cookie or ambient credential exists to abuse.
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, ReadBufferSize: 64 << 10, WriteBufferSize: 64 << 10}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ctx, cancel := context.WithCancel(b.ctx)
	s := &Session{bridge: b, ws: ws, ctx: ctx, cancel: cancel, calls: map[uint32]*Call{}}
	context.AfterFunc(ctx, func() { _ = ws.Close() })

	if err := b.attach(s); err != nil {
		b.logf("gui: renderer attach: %v", err)
		return
	}
	defer b.detach(s)
	if b.opts.Attached != nil {
		b.opts.Attached()
	}
	s.run()
}

// attach replays the retained pushes and subscribes s in one step, so it
// misses none and sees none twice.
func (b *Bridge) attach(s *Session) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, name := range b.order {
		if err := s.Push(name, b.retained[name]); err != nil {
			return err
		}
	}
	if err := s.Push("ready", map[string]any{}); err != nil {
		return err
	}
	b.sessions[s] = struct{}{}
	return nil
}

func (b *Bridge) detach(s *Session) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, s)
}

// Broadcast pushes v to every renderer.
func (b *Bridge) Broadcast(name string, v any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.broadcastLocked(name, v)
}

// Retain pushes v to every renderer and keeps it for later ones; key tells
// retained pushes of one name apart ("watch:stateChanged").
func (b *Bridge) Retain(name string, v any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.retained[name]; !ok {
		b.order = append(b.order, name)
	}
	b.retained[name] = v
	b.broadcastLocked(name, v)
}

// Forget drops retained pushes (a switch to another daemon).
func (b *Bridge) Forget(names ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, name := range names {
		if _, ok := b.retained[name]; !ok {
			continue
		}
		delete(b.retained, name)
		for i, n := range b.order {
			if n == name {
				b.order = append(b.order[:i], b.order[i+1:]...)
				break
			}
		}
	}
}

func (b *Bridge) broadcastLocked(name string, v any) {
	body, err := marshalAny(v)
	if err != nil {
		b.logf("gui: marshal push %s: %v", name, err)
		return
	}
	for s := range b.sessions {
		if err := s.send(serverFrame{Push: name, Data: body}); err != nil {
			s.cancel()
		}
	}
}

// Notify shows the user a transient message.
func (b *Bridge) Notify(level, format string, args ...any) {
	b.Broadcast("notify", map[string]string{"level": level, "message": fmt.Sprintf(format, args...)})
}
