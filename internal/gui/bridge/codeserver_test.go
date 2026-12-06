package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// fakeCodeServer answers as code-server does for its password: a request
// without the session cookie is refused, a websocket whose Origin is not the
// Host's too. It echoes what it got, and /ws echoes messages.
func fakeCodeServer(t *testing.T, session string) *httptest.Server {
	t.Helper()
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return r.Header.Get("Origin") == "http://"+r.Host
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(codeServerCookie)
		if err != nil || c.Value != session {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/ws" {
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				kind, msg, err := conn.ReadMessage()
				if err != nil {
					return
				}
				_ = conn.WriteMessage(kind, msg)
			}
		}
		if r.URL.Path == "/" || r.URL.Path == "/login" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, "<!doctype html><html><HEAD><title>VS Code</title><!-- %s --></HEAD><body></body></html>", r.Header.Get("Accept-Encoding"))
			return
		}
		other, _ := r.Cookie("theme")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "query": r.URL.RawQuery, "host": r.Host, "cookie": r.Header.Get("Cookie"),
			"other": func() string {
				if other == nil {
					return ""
				}
				return other.Value
			}(),
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// codeRig is a bridge whose editor proxies reach fake servers: the daemon's
// prepares hand out the servers in turn, by port.
type codeRig struct {
	cs *codeServers

	mu      sync.Mutex
	servers map[int]*httptest.Server
	next    []readyAs
	readies atomic.Int32
}

type readyAs struct {
	port    int
	session string
}

func newCodeRig(t *testing.T) *codeRig {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	b, err := New(Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	rig := &codeRig{cs: b.svc.codeServers, servers: map[int]*httptest.Server{}}
	rig.cs.portsPath = filepath.Join(t.TempDir(), "ports.json")
	rig.cs.ready = func(_ context.Context, _ instanceRef, step func(*fleetgrpc.CodeServerStep)) (*fleetgrpc.CodeServerReady, error) {
		rig.readies.Add(1)
		time.Sleep(20 * time.Millisecond)
		rig.mu.Lock()
		defer rig.mu.Unlock()
		if len(rig.next) == 0 {
			return nil, errors.New("no server to start")
		}
		r := rig.next[0]
		if len(rig.next) > 1 {
			rig.next = rig.next[1:]
		}
		if step != nil {
			step(&fleetgrpc.CodeServerStep{Text: "Starting VS Code"})
		}
		return &fleetgrpc.CodeServerReady{Port: int32(r.port), Session: r.session, Folder: "/workspaces/repo"}, nil
	}
	rig.cs.dial = func(ctx context.Context, _ instanceRef, port int) (io.ReadWriteCloser, error) {
		rig.mu.Lock()
		srv := rig.servers[port]
		rig.mu.Unlock()
		if srv == nil {
			return nil, fmt.Errorf("nothing listens on %d", port)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(rig.cs.drop)
	return rig
}

// serve makes a server listen as port in the instance, with session, and the
// one the next prepare finds.
func (r *codeRig) serve(t *testing.T, port int, session string) *httptest.Server {
	srv := fakeCodeServer(t, session)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.servers[port] = srv
	r.next = []readyAs{{port, session}}
	return srv
}

func (r *codeRig) open(t *testing.T) (*codeProxy, string) {
	t.Helper()
	ref := instanceRef{Fleet: "f", Instance: "one"}
	p, err := r.cs.proxy(ref)
	if err != nil {
		t.Fatal(err)
	}
	up, err := p.prepare(context.Background(), nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	return p, p.url(up.folder)
}

func get(t *testing.T, u string, header http.Header) (int, map[string]string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode == http.StatusFound {
		body = map[string]string{"location": resp.Header.Get("Location")}
	}
	return resp.StatusCode, body
}

func TestCodeProxyPassesItsOwnPathWithThePassword(t *testing.T) {
	rig := newCodeRig(t)
	rig.serve(t, 43117, "s1")
	p, page := rig.open(t)
	if want := fmt.Sprintf("http://127.0.0.1:%d/%s/?folder=%%2Fworkspaces%%2Frepo", p.port(), p.token); page != want {
		t.Fatalf("page = %s, want %s", page, want)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/%s", p.port(), p.token)

	code, got := get(t, base+"/stable-x/static/a.js?v=1", http.Header{"Cookie": {"theme=dark; code-server-session=forged"}})
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got["path"] != "/stable-x/static/a.js" || got["query"] != "v=1" || got["host"] != fmt.Sprintf("127.0.0.1:%d", p.port()) || got["other"] != "dark" {
		t.Errorf("the server got %v", got)
	}
	if strings.Contains(got["cookie"], "forged") {
		t.Errorf("a session the page sent went through: %q", got["cookie"])
	}

	if code, got := get(t, base+"?folder=/x", nil); code != http.StatusFound || got["location"] != "/"+p.token+"/?folder=/x" {
		t.Errorf("the bare path answers %d %v", code, got)
	}
	for _, u := range []string{
		fmt.Sprintf("http://127.0.0.1:%d/", p.port()),
		fmt.Sprintf("http://127.0.0.1:%d/wrong/stable-x", p.port()),
		fmt.Sprintf("http://127.0.0.1:%d/%s/", p.port(), p.token[:len(p.token)-1]),
	} {
		if code, _ := get(t, u, nil); code != http.StatusNotFound {
			t.Errorf("%s answers %d, want 404", u, code)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/", nil)
	req.Host = fmt.Sprintf("attacker.example:%d", p.port())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("another host's request answers %d, want 403", resp.StatusCode)
	}
}

func TestCodeProxyPutsTheFocusScriptIntoThePage(t *testing.T) {
	rig := newCodeRig(t)
	rig.serve(t, 43117, "s1")
	p, _ := rig.open(t)
	base := fmt.Sprintf("http://127.0.0.1:%d/%s", p.port(), p.token)
	read := func(u string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}

	resp, page := read(base + "/?folder=/w")
	tag := `<script src="/` + p.token + `/_fleet/focus.js"></script></HEAD>`
	if !strings.Contains(page, tag) {
		t.Errorf("the page has no focus script:\n%s", page)
	}
	if strings.Contains(page, "gzip") {
		t.Errorf("the page was asked for compressed: %s", page)
	}
	if resp.ContentLength != int64(len(page)) {
		t.Errorf("Content-Length %d for a page of %d", resp.ContentLength, len(page))
	}
	if _, other := read(base + "/login"); strings.Contains(other, "focus.js") {
		t.Errorf("another page got the script: %s", other)
	}

	resp, script := read(base + "/_fleet/focus.js")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(script, `fleet: "editor-click"`) {
		t.Errorf("focus.js: %d %s\n%s", resp.StatusCode, resp.Header.Get("Content-Type"), script)
	}
}

func TestCodeProxyCarriesWebsockets(t *testing.T) {
	rig := newCodeRig(t)
	rig.serve(t, 43117, "s1")
	p, _ := rig.open(t)
	origin := fmt.Sprintf("http://127.0.0.1:%d", p.port())
	conn, resp, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/%s/ws", p.port(), p.token), http.Header{"Origin": {origin}})
	if err != nil {
		t.Fatalf("dial: %v (%v)", err, resp)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := conn.ReadMessage(); err != nil || string(msg) != "ping" {
		t.Fatalf("echo = %q, %v", msg, err)
	}

	// Leaving the daemon closes what runs through the proxy.
	rig.cs.drop()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Error("the websocket outlived its proxy")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Error("the websocket stayed open after the proxy closed")
	}
}

func TestCodeProxyReadiesAServerThatStoppedAgain(t *testing.T) {
	rig := newCodeRig(t)
	first := rig.serve(t, 43117, "s1")
	p, _ := rig.open(t)
	base := fmt.Sprintf("http://127.0.0.1:%d/%s", p.port(), p.token)
	if code, _ := get(t, base+"/a", nil); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}

	// It stops when idle; the next start listens elsewhere, with another password.
	first.Close()
	rig.mu.Lock()
	delete(rig.servers, 43117)
	rig.mu.Unlock()

	resp, err := http.Post(base+"/mint-key", "text/plain", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || rig.readies.Load() != 1 {
		t.Errorf("a request with a body: %d after %d prepares, want 502 and no new prepare", resp.StatusCode, rig.readies.Load())
	}

	// With no server to start, the frame's page says so and tries again.
	req, _ := http.NewRequest(http.MethodGet, base+"/", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(page), `http-equiv="refresh"`) || !strings.Contains(string(page), "nothing listens on 43117") {
		t.Errorf("the frame's page when VS Code is gone: %d\n%s", resp.StatusCode, page)
	}

	rig.serve(t, 50001, "s2")
	before := rig.readies.Load()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if code, got := get(t, base+"/b", nil); code != http.StatusOK || got["path"] != "/b" {
				t.Errorf("after the restart: %d %v", code, got)
			}
		})
	}
	wg.Wait()
	if n := rig.readies.Load() - before; n != 1 {
		t.Errorf("prepared %d times, want one more for every request that failed together", n)
	}
}

func TestCodeProxyKeepsItsPort(t *testing.T) {
	rig := newCodeRig(t)
	rig.serve(t, 43117, "s1")
	p, _ := rig.open(t)
	port := p.port()
	rig.cs.drop()
	again, _ := rig.open(t)
	if again == p || again.port() != port {
		t.Errorf("port %d after a new start, want %d again", again.port(), port)
	}
	if again.token == p.token {
		t.Error("a new proxy kept the old one's path")
	}
}

func TestCodeServerOpenRefusesAStoppedInstance(t *testing.T) {
	rig := newCodeRig(t)
	rig.cs.s.b.link.noteState(&fleetgrpc.State{Fleets: map[string]*fleetgrpc.Fleet{"f": {Name: "f", Instances: []*fleetgrpc.Instance{
		{Name: "one", Status: fleetgrpc.InstanceStatus_INSTANCE_STATUS_STOPPED},
	}}}}, 0)
	_, err := rig.cs.open(context.Background(), instanceRef{Fleet: "f", Instance: "one"}, nil)
	if err == nil || !strings.Contains(err.Error(), "must be running") {
		t.Fatalf("err = %v", err)
	}
	if rig.readies.Load() != 0 {
		t.Error("asked the daemon for a stopped instance's server")
	}
}

func TestWithSession(t *testing.T) {
	got := withSession([]string{"a=1; code-server-session=x", "b=2"}, "s")
	if got != "code-server-session=s; a=1; b=2" {
		t.Errorf("Cookie = %q", got)
	}
}
