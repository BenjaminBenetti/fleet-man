package bridge

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
)

// Exec answers with what it was asked, on the side and with the code it is
// told; or as d.exec says.
func (d *fakeDaemon) Exec(s grpc.BidiStreamingServer[fleetgrpc.ExecIn, fleetgrpc.ExecOut]) error {
	first, err := s.Recv()
	if err != nil {
		return err
	}
	start := first.GetStart()
	d.mu.Lock()
	run, stream := d.exec, d.execStream
	d.mu.Unlock()
	if stream != nil {
		return stream(start, s)
	}
	if run != nil {
		out, code := run(start.GetArgv())
		if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: []byte(out)}}); err != nil {
			return err
		}
		return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{Code: int32(code)}}})
	}
	var stdin []byte
	for {
		in, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		stdin = append(stdin, in.GetStdin()...)
	}
	out := fmt.Sprintf("%s/%s %q %v %q quiet=%v", start.GetFleet(), start.GetInstance(), start.GetArgv(), start.GetEnv(), stdin, start.GetQuiet())
	if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stdout{Stdout: []byte(out)}}); err != nil {
		return err
	}
	if err := s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Stderr{Stderr: []byte(strings.Repeat("e", 10))}}); err != nil {
		return err
	}
	return s.Send(&fleetgrpc.ExecOut{Msg: &fleetgrpc.ExecOut_Exit{Exit: &fleetgrpc.ExecExit{Code: 3}}})
}

func TestInstanceExec(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("stateChanged", nil)
	raw, werr := c.call("instance.exec", map[string]any{"fleet": "alpha", "instance": "one", "argv": []string{"cat", "-"}, "env": map[string]string{"A": "b"}, "stdin": "hello"})
	if werr != nil {
		t.Fatal(werr)
	}
	var got execResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := execResult{Stdout: `alpha/one ["cat" "-"] map[A:b] "hello" quiet=true`, Stderr: "eeeeeeeeee", Code: 3}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCappedBuffer(t *testing.T) {
	b := cappedBuffer{limit: 4}
	for _, s := range []string{"ab", "cde", "f"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Errorf("%q: %d, %v", s, n, err)
		}
	}
	if b.String() != "abcd" || !b.over {
		t.Errorf("%q, over %v", b.String(), b.over)
	}
}

func TestHTTPFetch(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Echo", r.Header.Get("X-Ask"))
		w.WriteHeader(http.StatusTeapot)
		fmt.Fprintf(w, "%s %s", r.Method, body)
	}))
	defer srv.Close()
	type result struct {
		Status  int
		Headers map[string]string
		Body    string
	}
	fetch := func(params map[string]any) result {
		t.Helper()
		raw, werr := c.call("http.fetch", params)
		if werr != nil {
			t.Fatal(werr)
		}
		var r result
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := fetch(map[string]any{"url": srv.URL, "method": "post", "headers": map[string]string{"X-Ask": "yes"}, "body": "hi"})
	if r.Status != http.StatusTeapot || r.Headers["x-echo"] != "yes" || r.Body != "POST hi" {
		t.Errorf("%+v", r)
	}
	if r := fetch(map[string]any{"url": srv.URL, "binary": true}); r.Body != "R0VUIA==" {
		t.Errorf("binary: %q", r.Body)
	}
	for _, u := range []string{"file:///etc/passwd", "", "unix:/x"} {
		if _, werr := c.call("http.fetch", map[string]any{"url": u}); werr == nil {
			t.Errorf("fetched %q", u)
		}
	}
}

// The plugins are pushed, and made, kept for and removed by the window.
func TestPluginMethods(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	if _, werr := c.call("plugins.new", map[string]any{"id": "mine"}); werr != nil {
		t.Fatal(werr)
	}
	raw, werr := c.call("plugins.stored", map[string]any{"id": "mine"})
	if werr != nil || string(raw) != "{}" {
		t.Errorf("nothing is kept yet: %s, %v", raw, werr)
	}
	if _, werr := c.call("plugins.store", map[string]any{"id": "mine", "key": "k", "value": []int{1}}); werr != nil {
		t.Fatal(werr)
	}
	if raw, _ := c.call("plugins.stored", map[string]any{"id": "mine"}); !strings.Contains(strings.ReplaceAll(string(raw), " ", ""), `"k":[`) {
		t.Errorf("kept %s", raw)
	}
	if _, werr := c.call("plugins.report", map[string]any{"id": "mine", "kind": "runtime", "message": "boom"}); werr != nil {
		t.Fatal(werr)
	}
	if st, err := plugins.ReadStatus("mine"); err != nil || len(st.Runtime) != 1 {
		t.Errorf("status %+v, %v", st, err)
	}
	file := filepath.Join(t.TempDir(), "mine.zip")
	if _, werr := c.call("plugins.export", map[string]any{"ids": []string{"mine"}, "path": file}); werr != nil {
		t.Fatal(werr)
	}
	if _, werr := c.call("plugins.remove", map[string]any{"id": "mine"}); werr != nil {
		t.Fatal(werr)
	}
	if list, _ := plugins.Scan(); len(list) != 0 {
		t.Errorf("left %v", list)
	}
	raw, werr = c.call("plugins.inspect", map[string]any{"path": file})
	var found []plugins.Shared
	if werr != nil || json.Unmarshal(raw, &found) != nil || len(found) != 1 || found[0].ID != "mine" || found[0].Folder != "mine" {
		t.Errorf("inspected %s, %v", raw, werr)
	}
	if _, werr := c.call("plugins.import", map[string]any{"path": file, "picks": []plugins.Pick{{Folder: "mine", ID: "yours"}}}); werr != nil {
		t.Fatal(werr)
	}
	if _, err := plugins.Find("yours"); err != nil {
		t.Error(err)
	}
	for _, method := range []string{"plugins.new", "plugins.remove", "plugins.store", "plugins.stored"} {
		if _, werr := c.call(method, map[string]any{"id": "../x", "key": "k", "value": 1}); werr == nil {
			t.Errorf("%s took a bad id", method)
		}
	}
	// A window that comes later is told, too.
	later := dial(t, b, url)
	later.push("plugins", nil)
}

func TestAgentCommand(t *testing.T) {
	startDaemon(t)
	b, _ := startBridge(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	arg := func(prompt, dir string) string {
		raw, err := json.Marshal(agentArg{Prompt: prompt, Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if _, err := agentCommand(b, arg("Set it up with me.", "")); err == nil {
		t.Error("there is no agent, yet there is a command")
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := agentCommand(b, arg("Set it up with me.", ""))
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != home || len(cmd.Args) != 2 || cmd.Args[1] != "/fleet-admiral Set it up with me." {
		t.Errorf("in %s: %q", cmd.Dir, cmd.Args)
	}
	dir := t.TempDir()
	if cmd, err = agentCommand(b, arg("Set it up with me.", dir)); err != nil || cmd.Dir != dir {
		t.Errorf("in a folder that is named: %v, %v", cmd, err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"no prompt":             arg("  ", ""),
		"no argument":           "",
		"a relative folder":     arg("Go.", "plugins"),
		"a folder not there":    arg("Go.", filepath.Join(dir, "none")),
		"a file for the folder": arg("Go.", file),
	} {
		if _, err := agentCommand(b, bad); err == nil {
			t.Errorf("%s, yet there is a command", name)
		}
	}
}

type agentEvent struct {
	Session string   `json:"session"`
	Exit    *ptyExit `json:"exit"`
}

// agentEvent is the next event of the agent's terminal id.
func (c *client) agentEvent(id uint32) (e agentEvent) {
	c.t.Helper()
	for {
		_ = c.ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		kind, raw, err := c.ws.ReadMessage()
		if err != nil {
			c.t.Fatal(err)
		}
		var f serverFrame
		if kind != websocket.TextMessage || json.Unmarshal(raw, &f) != nil || f.ID != id {
			continue // what the terminal shows, and pushes
		}
		if err := json.Unmarshal(f.Event, &e); err != nil {
			c.t.Fatalf("%s: %v", raw, err)
		}
		return e
	}
}

func TestAgentSession(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	was := sessionInterval
	sessionInterval = 10 * time.Millisecond
	t.Cleanup(func() { sessionInterval = was })
	const first, second = "641dd9f8-f20e-45b8-8dcd-d8975f396512", "7e490260-e525-471b-8e17-10f8dc23e4bc"
	// It says which conversation it is in, goes to another on a line of input,
	// and takes its record with it on the next, as Claude Code does.
	bin, conf := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLAUDE_CONFIG_DIR", conf)
	script := `#!/bin/sh
f="$CLAUDE_CONFIG_DIR/sessions/$$.json"
mkdir -p "$CLAUDE_CONFIG_DIR/sessions"
say() { printf '{"pid": %d, "sessionId": "%s", "startedAt": 9999999999999}' $$ "$1" >"$f"; }
say "$2"; read x; say ` + second + `; read x; rm "$f"
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]agentArg{
		"a flag for an id":     {Prompt: "Go.", Session: "--dangerously-skip-permissions"},
		"a resume of no id":    {Prompt: "Go.", Resume: true},
		"another way to write": {Prompt: "Go.", Session: "{" + first + "}"},
	} {
		raw, _ := json.Marshal(bad)
		if _, err := agentCommand(b, string(raw)); err == nil {
			t.Errorf("%s, yet there is a command", name)
		}
	}
	raw, _ := json.Marshal(agentArg{Prompt: "Go.", Session: first, Resume: true})
	cmd, err := agentCommand(b, string(raw))
	if err != nil || len(cmd.Args) != 3 || cmd.Args[1] != "--resume" || cmd.Args[2] != first {
		t.Errorf("a resume: %v, %v", cmd, err)
	}

	c := dial(t, b, url)
	raw, _ = json.Marshal(agentArg{Prompt: "Go.", Session: first})
	id := c.start("pty.local", map[string]any{"kind": "agent", "arg": string(raw)})
	event := func() agentEvent { t.Helper(); return c.agentEvent(id) }
	enter := func() {
		t.Helper()
		if err := c.ws.WriteMessage(websocket.BinaryMessage, append(binary.BigEndian.AppendUint32(nil, id), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if e := event(); e.Session != first {
		t.Fatalf("at first: %+v", e)
	}
	enter()
	if e := event(); e.Session != second {
		t.Fatalf("after a change: %+v", e)
	}
	enter()
	if e := event(); e.Exit == nil || e.Exit.Code != 0 {
		t.Fatalf("at the end: %+v", e)
	}
}

// A Codex tab over a restart of the GUI: its bridge ends with the agent in it,
// and another goes on with that very conversation, or starts over.
func TestCodexSessionAfterRestart(t *testing.T) {
	startDaemon(t)
	was := sessionInterval
	sessionInterval = 10 * time.Millisecond
	t.Cleanup(func() { sessionInterval = was })
	bin, home, dir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", home)
	// As Codex does, it picks its own id, cuts it short in the title, and keeps
	// the conversation in a file. NEXT is the id of the next new one. It logs its
	// folder and arguments, and fails to resume what has no file.
	const script = `#!/bin/sh
{ pwd; printf '%s\n' "$@"; } >"$CODEX_HOME/ran"
day="$CODEX_HOME/sessions/2026/12/21"
mkdir -p "$day"
if [ "$3" = resume ]; then
  for id; do :; done
  [ -f "$day/rollout-2026-12-21T17-33-59-$id.jsonl" ] || { echo "ERROR: No saved session found with ID $id."; exit 1; }
else
  id=$(cat "$CODEX_HOME/NEXT")
  printf '{"type":"session_meta","payload":{"id":"%s","thread_source":"user"}}\n' "$id" >"$day/rollout-2026-12-21T17-33-59-$id.jsonl"
fi
printf '\033]0;%.29s...\007' "$id"
read x
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	const first, unrelated, second = "01a29af4-6e1d-7080-8cf8-44a5628b922a", "01a29af4-ce8a-7e53-83d3-8aec5dca83e9", "01a29af4-dddf-7da2-9d9c-d8186b30dbf5"
	// run starts the tab in a GUI of its own, and gives what it was told and ran.
	run := func(next string, a agentArg) (agentEvent, []string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "NEXT"), []byte(next), 0o600); err != nil {
			t.Fatal(err)
		}
		b, url := startBridge(t)
		c := dial(t, b, url)
		raw, _ := json.Marshal(a)
		e := c.agentEvent(c.start("pty.local", map[string]any{"kind": "agent", "arg": string(raw)}))
		_ = c.ws.Close() // the GUI is gone, and the agent with it
		ran, err := os.ReadFile(filepath.Join(home, "ran"))
		if err != nil {
			t.Fatal(err)
		}
		return e, strings.Split(strings.TrimSpace(string(ran)), "\n")
	}
	// inDir compares the folders, not their paths: pwd resolves symlinks, and
	// macOS keeps its temporary folders behind one.
	inDir := func(what, got string) {
		t.Helper()
		g, err := os.Stat(got)
		if err != nil {
			t.Fatalf("%s: ran in %q, want %q: %v", what, got, dir, err)
		}
		w, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(g, w) {
			t.Errorf("%s: ran in %q, want %q", what, got, dir)
		}
	}
	tab := agentArg{Prompt: "Go.", Dir: dir, Agent: "Codex"}
	e, _ := run(first, tab)
	if e.Session != first {
		t.Fatalf("a new tab: %+v, want %s", e, first)
	}
	tab.Session = e.Session
	run(unrelated, agentArg{Prompt: "Go.", Dir: dir, Agent: "Codex"}) // a later one in the same folder

	resume := tab
	resume.Resume = true
	e, ran := run(second, resume)
	inDir("resume", ran[0])
	if e.Session != first || !slices.Contains(ran, "resume") || ran[len(ran)-1] != first || slices.Contains(ran, "Go.") {
		t.Errorf("resume: %+v, ran %q", e, ran)
	}

	over := agentArg{Prompt: "Go.", Dir: dir, Agent: "Codex"}
	e, ran = run(second, over)
	inDir("start over", ran[0])
	if e.Session != second || slices.Contains(ran, "resume") || ran[len(ran)-1] != "Go." {
		t.Errorf("start over: %+v, ran %q", e, ran)
	}

	resume.Session = "01a29af4-0000-7080-8cf8-44a5628b922a"
	if e, _ = run(second, resume); e.Exit == nil || e.Exit.Code != 1 {
		t.Errorf("a conversation that is gone: %+v", e)
	}
}

func TestTitleScanner(t *testing.T) {
	const bel, st = "\x1b]0;one\x07", "\x1b]2;two\x1b\\"
	for name, tc := range map[string]struct{ out, want string }{
		"none":           {"text \x1b[1m", ""},
		"the last":       {bel + "text" + st, "two"},
		"cleared":        {bel + "\x1b]0;\x07", ""},
		"another kind":   {bel + "\x1b]8;;http://x\x07", "one"},
		"broken off":     {bel + "\x1b]0;half\x1b[1mtext\x07", "one"},
		"with semicolon": {"\x1b]0;a;b\x07", "a;b"},
	} {
		whole, bytewise := &titleScanner{}, &titleScanner{}
		whole.scan([]byte(tc.out))
		for i := range len(tc.out) {
			bytewise.scan([]byte(tc.out[i : i+1]))
		}
		if whole.last() != tc.want || bytewise.last() != tc.want {
			t.Errorf("%s: %q, by the byte %q, want %q", name, whole.last(), bytewise.last(), tc.want)
		}
	}
}

// Another process asks the window through the bridge.
func TestAsk(t *testing.T) {
	startDaemon(t)
	b, url := startBridge(t)
	c := dial(t, b, url)
	c.push("ready", nil)
	ask := func(token, what string) (int, askReply) {
		t.Helper()
		resp, err := http.Post(url+"/ask?token="+token, "application/json", strings.NewReader(fmt.Sprintf(`{"what": %q, "params": {"x": 1}}`, what)))
		if err != nil {
			t.Error(err)
			return 0, askReply{}
		}
		defer resp.Body.Close()
		var r askReply
		_ = json.NewDecoder(resp.Body).Decode(&r)
		return resp.StatusCode, r
	}
	if code, _ := ask("wrong", "plugin.open"); code != http.StatusForbidden {
		t.Errorf("without the token: %d", code)
	}
	answer := func(what string, fields map[string]any) askReply {
		t.Helper()
		done := make(chan askReply, 1)
		go func() {
			_, r := ask(b.Token(), what)
			done <- r
		}()
		var q struct {
			N      int
			What   string
			Params json.RawMessage
		}
		raw := c.push("ask", nil)
		if err := json.Unmarshal(raw, &q); err != nil || q.What != what || string(q.Params) != `{"x":1}` {
			t.Fatalf("asked %s: %v", raw, err)
		}
		fields["n"] = q.N
		if _, werr := c.call("ask.answer", fields); werr != nil {
			t.Fatal(werr)
		}
		return <-done
	}
	if r := answer("plugin.open", map[string]any{"result": map[string]any{"ok": true}}); string(r.Result) != `{"ok":true}` || r.Error != "" {
		t.Errorf("%+v", r)
	}
	if r := answer("plugin.shot", map[string]any{"error": "no such pane"}); r.Error != "no such pane" {
		t.Errorf("%+v", r)
	}
	if _, werr := c.call("ask.answer", map[string]any{"n": 99}); werr != nil {
		t.Errorf("a late answer: %v", werr)
	}
}

func TestTerminalCommand(t *testing.T) {
	b := &Bridge{}
	argv, err := b.shellArgv(t.Context(), ptyParams{Command: []string{"htop", "-d 5"}}, ptySize{})
	if err != nil || !slices.ContainsFunc(argv, func(w string) bool { return strings.Contains(w, "htop") && strings.Contains(w, "'-d 5'") }) {
		t.Errorf("%q, %v", argv, err)
	}
}
