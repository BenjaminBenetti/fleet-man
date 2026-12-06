package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetpaths"
)

// codeserver.go is the bridge's half of the editor panels: VS Code for the web
// (code-server) in an instance, readied by the daemon (PrepareCodeServer) and
// framed by the renderer. Each instance gets a proxy on this machine's
// loopback that passes requests on to its code-server over Forward, with the
// session cookie the server takes, so the page never holds the server's
// password. Every local user can reach the port: a path of its own, a secret
// like the bridge's token, is the access boundary, and anything else is not
// found. A request the server does not answer (it stopped when idle, the
// instance restarted) readies it again and goes once more.
//
// An instance keeps its port from one GUI start to the next where it can:
// VS Code keeps unsaved edits and open editors in the page's storage, which is
// the origin's, and the port is part of the origin.

// codeServerPrepareTimeout bounds readying a server: a first one downloads
// and copies in a release of some 250 MB.
const codeServerPrepareTimeout = 20 * time.Minute

// codeServerCookie is the cookie code-server takes its password in.
const codeServerCookie = "code-server-session"

// codeFocusPath is where, under its own path, a proxy serves codeFocusScript.
const codeFocusPath = "/_fleet/focus.js"

// codeFocusScript goes into VS Code's page: it tells the app when the user
// clicks in the editor, which the app cannot see for itself in a frame of
// another site (a click that moves the focus from one editor's frame to
// another's tells the app's page nothing).
const codeFocusScript = `// fleet: tells the app when the user clicks in this editor.
addEventListener("pointerdown", () => parent.postMessage({ fleet: "editor-click" }, "*"), true);
`

// codePageLimit bounds the page the script goes into.
const codePageLimit = 4 << 20

// codeServers are the editor proxies, by instance.
type codeServers struct {
	s *services

	mu      sync.Mutex
	proxies map[string]*codeProxy
	// ready readies the instance's server (a var so tests stand in for the
	// daemon).
	ready func(ctx context.Context, ref instanceRef, step func(*fleetgrpc.CodeServerStep)) (*fleetgrpc.CodeServerReady, error)
	// dial opens a connection to port in the instance (a var so tests stand
	// in for Forward).
	dial func(ctx context.Context, ref instanceRef, port int) (io.ReadWriteCloser, error)
	// portsPath is where the instances' ports are remembered.
	portsPath string
}

func newCodeServers(s *services) *codeServers {
	cs := &codeServers{s: s, proxies: map[string]*codeProxy{}, portsPath: filepath.Join(fleetpaths.Dir(), "gui", "code-server-ports.json")}
	cs.ready = cs.prepareRPC
	cs.dial = func(ctx context.Context, ref instanceRef, port int) (io.ReadWriteCloser, error) {
		d, err := s.dialer(ctx, ref, port, false)
		if err != nil {
			return nil, err
		}
		return d()
	}
	return cs
}

func (b *Bridge) registerCodeServer() {
	// codeServer.open readies the instance's VS Code, with a {step} event for
	// each step under way, and ends with {url}: the page to frame.
	b.onStream("codeServer.open", func(c *Call, raw json.RawMessage) error {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return err
		}
		u, err := b.svc.codeServers.open(c.ctx, p, func(st *fleetgrpc.CodeServerStep) {
			_ = c.Emit(map[string]any{"step": map[string]any{"text": st.GetText(), "done": st.GetDone(), "total": st.GetTotal()}})
		})
		if err != nil {
			return err
		}
		return c.Emit(map[string]string{"url": u})
	})
}

// prepareRPC readies the instance's server through the daemon.
func (cs *codeServers) prepareRPC(ctx context.Context, ref instanceRef, step func(*fleetgrpc.CodeServerStep)) (*fleetgrpc.CodeServerReady, error) {
	var ready *fleetgrpc.CodeServerReady
	err := cs.s.b.link.call(ctx, codeServerPrepareTimeout, func(ctx context.Context, svc fleetgrpc.FleetServiceClient) error {
		stream, err := svc.PrepareCodeServer(ctx, &fleetgrpc.PrepareCodeServerRequest{Fleet: ref.Fleet, Instance: ref.Instance})
		if err != nil {
			return err
		}
		for {
			ev, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return errors.New("the daemon ended without saying where VS Code listens")
			}
			if err != nil {
				return err
			}
			if r := ev.GetReady(); r != nil {
				ready = r
				return nil
			}
			if st := ev.GetStep(); st != nil && step != nil {
				step(st)
			}
		}
	})
	return ready, err
}

// open readies the instance's server and returns the page to frame.
func (cs *codeServers) open(ctx context.Context, ref instanceRef, step func(*fleetgrpc.CodeServerStep)) (string, error) {
	if err := cs.running(ref); err != nil {
		return "", err
	}
	p, err := cs.proxy(ref)
	if err != nil {
		return "", err
	}
	up, err := p.prepare(ctx, step, -1)
	if err != nil {
		return "", err
	}
	return p.url(up.folder), nil
}

func (cs *codeServers) running(ref instanceRef) error {
	f := fleetNamed(cs.s.b.link.lastState(), ref.Fleet)
	if f == nil {
		return fmt.Errorf("Fleet no longer exists") //nolint:staticcheck // shown to the user as is
	}
	for _, i := range f.GetInstances() {
		if i.GetName() == ref.Instance {
			if i.GetStatus() != fleetgrpc.InstanceStatus_INSTANCE_STATUS_RUNNING {
				return fmt.Errorf("Instance must be running to open VS Code") //nolint:staticcheck // shown to the user as is
			}
			return nil
		}
	}
	return fmt.Errorf("Instance no longer exists: %s", ref.key()) //nolint:staticcheck // shown to the user as is
}

// proxy is the instance's proxy, started on first use.
func (cs *codeServers) proxy(ref instanceRef) (*codeProxy, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if p := cs.proxies[ref.key()]; p != nil {
		return p, nil
	}
	p, err := newCodeProxy(cs, ref)
	if err != nil {
		return nil, err
	}
	cs.proxies[ref.key()] = p
	return p, nil
}

// drop closes every proxy: the daemon they reach is left, or the GUI ends.
func (cs *codeServers) drop() {
	cs.mu.Lock()
	proxies := cs.proxies
	cs.proxies = map[string]*codeProxy{}
	cs.mu.Unlock()
	for _, p := range proxies {
		p.close()
	}
}

// portKey names an instance among the remembered ports: of the daemon the GUI
// is on.
func portKey(ref instanceRef) string { return endpointKey() + "|" + ref.key() }

// listen opens the instance's proxy port: the one it had before when that is
// free, else a new one, which is remembered.
func (cs *codeServers) listen(ref instanceRef) (net.Listener, error) {
	ports := map[string]int{}
	if raw, err := os.ReadFile(cs.portsPath); err == nil {
		_ = json.Unmarshal(raw, &ports)
	}
	if port := ports[portKey(ref)]; port > 0 {
		if ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			return ln, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ports[portKey(ref)] = ln.Addr().(*net.TCPAddr).Port
	if raw, err := json.MarshalIndent(ports, "", "  "); err == nil {
		if err := os.MkdirAll(filepath.Dir(cs.portsPath), 0o755); err == nil {
			_ = atomicfile.Write(cs.portsPath, raw, 0o600)
		}
	}
	return ln, nil
}

// codeUpstream is the server a proxy reaches: its port in the instance, its
// password, its folder; gen counts the prepares that found it.
type codeUpstream struct {
	gen     int
	port    int
	session string
	folder  string
}

// codeProxy is one instance's proxy.
type codeProxy struct {
	cs    *codeServers
	ref   instanceRef
	token string
	ln    net.Listener
	srv   *http.Server
	rp    *httputil.ReverseProxy
	tr    *http.Transport

	// prep runs one prepare at a time.
	prep sync.Mutex
	mu   sync.Mutex
	up   codeUpstream
	// conns are the connections to the server that are open, closed with
	// the proxy (an upgraded one, a websocket, is no longer the server's).
	conns map[*codeConn]struct{}
}

func newCodeProxy(cs *codeServers, ref instanceRef) (*codeProxy, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	ln, err := cs.listen(ref)
	if err != nil {
		return nil, err
	}
	p := &codeProxy{cs: cs, ref: ref, token: base64.RawURLEncoding.EncodeToString(raw[:]), ln: ln, conns: map[*codeConn]struct{}{}}
	p.tr = &http.Transport{
		DialContext:         p.dialContext,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite:        p.rewrite,
		Transport:      p,
		ModifyResponse: p.withFocusScript,
		ErrorHandler:   p.fail,
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

func (p *codeProxy) port() int { return p.ln.Addr().(*net.TCPAddr).Port }

// url is the page that opens folder.
func (p *codeProxy) url(folder string) string {
	u := fmt.Sprintf("http://127.0.0.1:%d/%s/", p.port(), p.token)
	if folder != "" {
		u += "?folder=" + url.QueryEscape(folder)
	}
	return u
}

func (p *codeProxy) close() {
	_ = p.srv.Close()
	p.tr.CloseIdleConnections()
	p.mu.Lock()
	conns := p.conns
	p.conns = map[*codeConn]struct{}{}
	p.mu.Unlock()
	for c := range conns {
		_ = c.ReadWriteCloser.Close()
	}
}

// prepare readies the server and makes it the one requests go to. A prepare
// after a failed request (seen, the gen it went to) is shared: one that
// another request already did since serves it too.
func (p *codeProxy) prepare(ctx context.Context, step func(*fleetgrpc.CodeServerStep), seen int) (codeUpstream, error) {
	p.prep.Lock()
	defer p.prep.Unlock()
	cur := p.current()
	if seen >= 0 && cur.port != 0 && cur.gen != seen {
		return cur, nil
	}
	ready, err := p.cs.ready(ctx, p.ref, step)
	if err != nil {
		return codeUpstream{}, err
	}
	if ready.GetPort() < 1 || ready.GetPort() > 65535 || ready.GetSession() == "" {
		return codeUpstream{}, fmt.Errorf("the daemon said VS Code listens on port %d", ready.GetPort())
	}
	up := codeUpstream{gen: cur.gen + 1, port: int(ready.GetPort()), session: ready.GetSession(), folder: ready.GetFolder()}
	p.mu.Lock()
	p.up = up
	p.mu.Unlock()
	return up, nil
}

func (p *codeProxy) current() codeUpstream {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.up
}

// ServeHTTP answers what comes under the proxy's own path, from this machine.
func (p *codeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.ownHost(r.Host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest, ok := p.strip(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if rest == codeFocusPath {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = io.WriteString(w, codeFocusScript)
		return
	}
	if rest == "" {
		to := "/" + p.token + "/"
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	p.rp.ServeHTTP(w, r)
}

// ownHost reports whether a request names the proxy's own address: a page
// of another site that a DNS name of its own points here does not.
func (p *codeProxy) ownHost(host string) bool {
	port := strconv.Itoa(p.port())
	return host == "127.0.0.1:"+port || host == "localhost:"+port
}

// strip returns what follows the proxy's path in path ("" for the path
// itself), and false for any other path.
func (p *codeProxy) strip(path string) (string, bool) {
	if !strings.HasPrefix(path, "/") {
		return "", false
	}
	seg, rest, more := strings.Cut(path[1:], "/")
	if subtle.ConstantTimeCompare([]byte(seg), []byte(p.token)) != 1 {
		return "", false
	}
	if !more {
		return "", true
	}
	return "/" + rest, true
}

// rewrite takes the proxy's path off a request, keeping its Host: the server
// checks a websocket's Origin against it.
func (p *codeProxy) rewrite(pr *httputil.ProxyRequest) {
	pr.Out.URL.Scheme = "http"
	pr.Out.URL.Host = "code-server"
	pr.Out.URL.Path, _ = p.strip(pr.In.URL.Path)
	pr.Out.URL.RawPath = ""
	if pr.In.URL.RawPath != "" {
		pr.Out.URL.RawPath, _ = p.strip(pr.In.URL.RawPath)
	}
	pr.Out.Host = pr.In.Host
	if pr.Out.URL.Path == "/" {
		// The page comes as it is, for the focus script to go into.
		pr.Out.Header.Del("Accept-Encoding")
	}
}

// withFocusScript puts codeFocusScript into VS Code's page.
func (p *codeProxy) withFocusScript(resp *http.Response) error {
	if resp.Request.URL.Path != "/" || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	body := resp.Body
	page, err := io.ReadAll(io.LimitReader(body, codePageLimit+1))
	if err != nil {
		return err
	}
	if len(page) > codePageLimit {
		// Not a page to change: it goes as it came.
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(page), body), body}
		return nil
	}
	_ = body.Close()
	tag := `<script src="/` + p.token + codeFocusPath + `"></script>`
	if i := bytes.Index(bytes.ToLower(page), []byte("</head>")); i >= 0 {
		page = append(page[:i:i], append([]byte(tag), page[i:]...)...)
	}
	resp.Body = io.NopCloser(bytes.NewReader(page))
	resp.ContentLength = int64(len(page))
	resp.Header.Set("Content-Length", strconv.Itoa(len(page)))
	return nil
}

// RoundTrip sends a request to the server with its password; one the server
// does not answer readies it again and, when it can be sent twice, goes once
// more.
func (p *codeProxy) RoundTrip(req *http.Request) (*http.Response, error) {
	up := p.current()
	if up.port == 0 {
		var err error
		if up, err = p.prepare(req.Context(), nil, up.gen); err != nil {
			return nil, err
		}
	}
	resp, err := p.send(req, up)
	if err == nil || req.Context().Err() != nil || (req.Body != nil && req.Body != http.NoBody) {
		return resp, err
	}
	again, perr := p.prepare(req.Context(), nil, up.gen)
	if perr != nil {
		return nil, fmt.Errorf("%w (readying VS Code again: %v)", err, perr)
	}
	return p.send(req, again)
}

func (p *codeProxy) send(req *http.Request, up codeUpstream) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme = "http"
	// The transport dials this "address" through Forward to the server's port.
	out.URL.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(up.port))
	out.Header.Set("Cookie", withSession(req.Header.Values("Cookie"), up.session))
	return p.tr.RoundTrip(out)
}

// withSession is a Cookie header of the page's own cookies and the server's
// password.
func withSession(headers []string, session string) string {
	parts := []string{codeServerCookie + "=" + session}
	for _, h := range headers {
		for _, c := range strings.Split(h, ";") {
			c = strings.TrimSpace(c)
			if name, _, _ := strings.Cut(c, "="); c != "" && strings.TrimSpace(name) != codeServerCookie {
				parts = append(parts, c)
			}
		}
	}
	return strings.Join(parts, "; ")
}

func (p *codeProxy) dialContext(ctx context.Context, _, addr string) (net.Conn, error) {
	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, err
	}
	rwc, err := p.cs.dial(ctx, p.ref, port)
	if err != nil {
		return nil, err
	}
	c := &codeConn{ReadWriteCloser: rwc, p: p}
	p.mu.Lock()
	p.conns[c] = struct{}{}
	p.mu.Unlock()
	return c, nil
}

// fail answers a request the server could not: a page saying why, for a
// panel that shows it.
func (p *codeProxy) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		p.cs.s.b.logf("gui: VS Code for %s: %v", p.ref.key(), err)
	}
	if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "iframe" && dest != "document" {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// The page tries again by itself: the daemon may be back in a moment (it
	// restarted, the link to it dropped).
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = fmt.Fprintf(w, codeFailPage, codeFailRetry, html.EscapeString(p.ref.key()), html.EscapeString(err.Error()))
}

// codeFailRetry is how many seconds the failure page waits to try again.
const codeFailRetry = 5

// codeFailPage is what the frame shows when VS Code does not answer.
const codeFailPage = `<!doctype html><meta charset="utf-8"><meta name="color-scheme" content="light dark">` +
	`<meta http-equiv="refresh" content="%d"><title>VS Code</title>` +
	`<body style="font:13px system-ui,sans-serif;color:GrayText;padding:2em;max-width:44em">` +
	`<p style="color:CanvasText">VS Code in %s is not reachable. Trying again…</p><p>%s</p>` +
	`<p><a href="" style="color:LinkText">Try now</a></p></body>`

// codeConn is a Forward stream as the transport's connection.
type codeConn struct {
	io.ReadWriteCloser
	p    *codeProxy
	once sync.Once
}

func (c *codeConn) Close() error {
	c.once.Do(func() {
		c.p.mu.Lock()
		delete(c.p.conns, c)
		c.p.mu.Unlock()
	})
	return c.ReadWriteCloser.Close()
}

// CloseWrite passes a half-close on to the stream.
func (c *codeConn) CloseWrite() error {
	if cw, ok := c.ReadWriteCloser.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *codeConn) LocalAddr() net.Addr              { return codeAddr{} }
func (c *codeConn) RemoteAddr() net.Addr             { return codeAddr{} }
func (c *codeConn) SetDeadline(time.Time) error      { return nil }
func (c *codeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *codeConn) SetWriteDeadline(time.Time) error { return nil }

// codeAddr is the address of a connection through Forward.
type codeAddr struct{}

func (codeAddr) Network() string { return "forward" }
func (codeAddr) String() string  { return "forward" }
