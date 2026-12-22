package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/agent"
	"github.com/BenjaminBenetti/fleet-man/internal/execstream"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
)

const (
	// execTimeout bounds a plugin's command in an instance, unless it says.
	execTimeout = 30 * time.Second
	// maxExecOutput bounds what one prints, each way.
	maxExecOutput = 8 << 20
	// fetchTimeout bounds a plugin's HTTP request, unless it says.
	fetchTimeout = 30 * time.Second
	// maxFetchBody bounds what one answers.
	maxFetchBody = 16 << 20
	// maxPluginTimeout bounds what a plugin may say.
	maxPluginTimeout = 10 * time.Minute
	// askTimeout bounds what the window is asked to do for the command line.
	askTimeout = 20 * time.Second
)

// ---- exec ----------------------------------------------------------------------

// cappedBuffer drops what is over its limit.
type cappedBuffer struct {
	bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.Len()
	if len(p) > room {
		b.over = true
		b.Buffer.Write(p[:room])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

type execResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Code      int    `json:"code"`
	Truncated bool   `json:"truncated"`
}

// execInstance runs a command in an instance and answers with its output.
func (b *Bridge) execInstance(c *Call, raw json.RawMessage) (any, error) {
	var p struct {
		instanceRef
		Argv      []string          `json:"argv"`
		Env       map[string]string `json:"env"`
		Stdin     string            `json:"stdin"`
		TimeoutMs int               `json:"timeoutMs"`
		Log       bool              `json:"log"`
	}
	if err := bind(raw, &p); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c.ctx, pluginTimeout(p.TimeoutMs, execTimeout))
	defer cancel()
	svc, err := b.link.service(ctx)
	if err != nil {
		return nil, err
	}
	out, errOut := cappedBuffer{limit: maxExecOutput}, cappedBuffer{limit: maxExecOutput}
	opts := execstream.Options{
		Fleet: p.Fleet, Instance: p.Instance, Argv: p.Argv, Env: p.Env,
		Stdout: &out, Stderr: &errOut, Quiet: !p.Log,
	}
	if p.Stdin != "" {
		opts.Stdin = strings.NewReader(p.Stdin)
	}
	code, err := execstream.Run(ctx, svc, opts)
	if err != nil {
		return nil, err
	}
	return execResult{Stdout: out.String(), Stderr: errOut.String(), Code: code, Truncated: out.over || errOut.over}, nil
}

func pluginTimeout(ms int, usual time.Duration) time.Duration {
	if ms <= 0 {
		return usual
	}
	return min(time.Duration(ms)*time.Millisecond, maxPluginTimeout)
}

// ---- http ----------------------------------------------------------------------

// fetch makes an HTTP request from this process: the window itself may not talk
// to the network, and other origins would not let it.
func fetch(c *Call, raw json.RawMessage) (any, error) {
	var p struct {
		URL       string            `json:"url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		Body      string            `json:"body"`
		TimeoutMs int               `json:"timeoutMs"`
		// Binary asks for the body in base64.
		Binary bool `json:"binary"`
	}
	if err := bind(raw, &p); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(p.URL, "https://") && !strings.HasPrefix(p.URL, "http://") {
		return nil, fmt.Errorf("not a web address: %q", p.URL)
	}
	ctx, cancel := context.WithTimeout(c.ctx, pluginTimeout(p.TimeoutMs, fetchTimeout))
	defer cancel()
	method := p.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(method), p.URL, strings.NewReader(p.Body))
	if err != nil {
		return nil, err
	}
	for k, v := range p.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxFetchBody {
		return nil, fmt.Errorf("%s answered more than %d MB", p.URL, maxFetchBody>>20)
	}
	headers := map[string]string{}
	for k := range resp.Header {
		headers[strings.ToLower(k)] = resp.Header.Get(k)
	}
	text := string(body)
	if p.Binary {
		text = base64.StdEncoding.EncodeToString(body)
	}
	return map[string]any{"status": resp.StatusCode, "headers": headers, "body": text, "url": resp.Request.URL.String()}, nil
}

// ---- the coding agent --------------------------------------------------------------

// agentArg is what the user's coding agent is started with: its first prompt,
// the folder of this machine it works in (the user's home when empty), and its
// conversation: the id a new one gets, or with Resume the one to go on with.
// Agent names the agent that is, or was, started; empty is the first there is.
type agentArg struct {
	Prompt  string `json:"prompt"`
	Dir     string `json:"dir"`
	Agent   string `json:"agent,omitempty"`
	Session string `json:"session,omitempty"`
	Resume  bool   `json:"resume,omitempty"`
}

// agentCommand starts the user's coding agent with the Fleet Admiral skill
// loaded and a first prompt of the renderer's: its own for work on a plugin,
// or a plugin's for whatever it guides the user through.
func agentCommand(b *Bridge, arg string) (*exec.Cmd, error) {
	var p agentArg
	if err := json.Unmarshal([]byte(arg), &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return nil, errors.New("the agent needs a prompt")
	}
	if (p.Session != "" || p.Resume) && !agent.ValidSession(p.Session) {
		return nil, fmt.Errorf("%q is not a conversation's id", p.Session)
	}
	dir := p.Dir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = home
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s is not an absolute path", dir)
	}
	if info, err := os.Stat(dir); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	// The guide the skill sends an agent to is part of the SDK.
	if err := b.installSDK(); err != nil {
		return nil, err
	}
	_ = admiralskill.EnsureInstalled()
	cmd, err := agent.CommandWithSkill(admiralskill.Name, p.Prompt, agent.Session{Agent: p.Agent, ID: p.Session, Resume: p.Resume})
	if err != nil {
		return nil, err
	}
	cmd.Dir = dir
	return cmd, nil
}

// installSDK puts what goes with the running app where plugins are written.
func (b *Bridge) installSDK() error {
	if b.opts.AppDir == "" {
		return nil
	}
	return plugins.InstallSDK(b.opts.AppDir)
}

// startPlugins builds the user's plugins and keeps them built.
func (s *services) startPlugins() {
	if err := s.b.installSDK(); err != nil {
		s.b.logf("gui: plugins: %v", err)
	}
	s.plugins.Run(s.ctx)
}

// ---- what the command line asks of the window ------------------------------------------

// asks are the questions put to the window.
type asks struct {
	mu   sync.Mutex
	next int
	open map[int]chan askReply
}

type askReply struct {
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

// ask has the window do something, and waits for its answer.
func (b *Bridge) ask(ctx context.Context, what string, params json.RawMessage) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	done := make(chan askReply, 1)
	b.asks.mu.Lock()
	b.asks.next++
	n := b.asks.next
	if b.asks.open == nil {
		b.asks.open = map[int]chan askReply{}
	}
	b.asks.open[n] = done
	b.asks.mu.Unlock()
	defer func() {
		b.asks.mu.Lock()
		delete(b.asks.open, n)
		b.asks.mu.Unlock()
	}()
	b.Broadcast("ask", map[string]any{"n": n, "what": what, "params": params})
	select {
	case r := <-done:
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		return r.Result, nil
	case <-ctx.Done():
		return nil, errors.New("the GUI's window did not answer")
	}
}

func (b *Bridge) answered(_ *Call, raw json.RawMessage) (any, error) {
	var p struct {
		N int `json:"n"`
		askReply
	}
	if err := bind(raw, &p); err != nil {
		return nil, err
	}
	b.asks.mu.Lock()
	defer b.asks.mu.Unlock()
	if done := b.asks.open[p.N]; done != nil {
		select {
		case done <- p.askReply:
		default:
		}
	}
	return nil, nil
}

// serveAsk is how another process of the user's asks the window (`fleet gui
// plugin open`).
func (b *Bridge) serveAsk(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(w, r) {
		return
	}
	var p struct {
		What   string          `json:"what"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply := askReply{}
	result, err := b.ask(r.Context(), p.What, p.Params)
	if err != nil {
		reply.Error = err.Error()
	}
	reply.Result = result
	body, _ := json.Marshal(reply)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// ---- methods -------------------------------------------------------------------------

func (b *Bridge) registerPlugins() {
	b.on("ask.answer", b.answered)
	b.on("instance.exec", b.execInstance)
	b.on("http.fetch", func(c *Call, raw json.RawMessage) (any, error) { return fetch(c, raw) })
	b.on("plugins.look", func(*Call, json.RawMessage) (any, error) { b.svc.plugins.Look(); return nil, nil })
	b.on("plugins.report", func(_ *Call, raw json.RawMessage) (any, error) {
		var p plugins.Report
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.plugins.Report(p)
	})
	b.on("plugins.new", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID, Name string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		made, err := plugins.New(p.ID, p.Name)
		if err != nil {
			return nil, err
		}
		b.svc.plugins.Look()
		return made, nil
	})
	b.on("plugins.remove", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		to, err := plugins.Remove(p.ID)
		if err != nil {
			return nil, err
		}
		b.svc.plugins.Look()
		b.svc.registries.Publish()
		return map[string]string{"trash": to}, nil
	})
	b.on("plugins.export", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			IDs  []string
			Path string
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, plugins.Export(p.IDs, p.Path)
	})
	b.on("plugins.inspect", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ Path string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return plugins.Inspect(p.Path)
	})
	b.on("plugins.import", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			Path  string
			Picks []plugins.Pick
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		err := b.svc.plugins.Import(p.Path, p.Picks)
		// What it replaced may have been of a registry.
		b.svc.registries.Publish()
		return nil, err
	})
	b.on("plugins.stored", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct{ ID string }
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return b.svc.stored.All(p.ID)
	})
	b.on("plugins.store", func(_ *Call, raw json.RawMessage) (any, error) {
		var p struct {
			ID    string
			Key   string
			Value json.RawMessage
		}
		if err := bind(raw, &p); err != nil {
			return nil, err
		}
		return nil, b.svc.stored.Set(p.ID, p.Key, p.Value)
	})
}
