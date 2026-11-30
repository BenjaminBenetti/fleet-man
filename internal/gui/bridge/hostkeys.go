package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/tui"
)

// hostKeys shows the user unknown SSH host keys, one at a time: an ssh://
// remote's (the local daemon refused the tunnel) and a git server's (the fleet
// host is cloning from it). Nothing is ever accepted without an explicit yes.
type hostKeys struct {
	b *Bridge

	mu    sync.Mutex
	seq   int
	queue []*hostKeyPrompt
	// declined are the url+fingerprint pairs the user turned down: background
	// reconnects stay quiet about them.
	declined map[string]bool
}

type hostKeyPrompt struct {
	id     string
	origin string // connect | add | ping | git
	key    *fleetgrpc.UnknownSSHHostKey
	answer func(line string) // line "" rejects
	// answered is set by the user's decision: there is only one.
	answered bool
	done     <-chan struct{}
}

// hostKeyView is the prompt as the renderer shows it.
type hostKeyView struct {
	ID     string          `json:"id"`
	Origin string          `json:"origin"`
	Key    json.RawMessage `json:"key"`
	Busy   bool            `json:"busy"`
	Queued int             `json:"queued"`
}

func newHostKeys(b *Bridge) *hostKeys {
	return &hostKeys{b: b, declined: map[string]bool{}}
}

func declineKey(url string, key *fleetgrpc.UnknownSSHHostKey) string {
	if len(key.GetKeys()) == 0 {
		return url
	}
	return url + "|" + key.GetKeys()[0].GetFingerprint()
}

func (h *hostKeys) publishLocked() {
	if len(h.queue) == 0 {
		h.b.Retain("hostKey", nil)
		return
	}
	p := h.queue[0]
	raw, err := marshaler.Marshal(p.key)
	if err != nil {
		h.b.logf("gui: marshal host key: %v", err)
		return
	}
	h.b.Retain("hostKey", hostKeyView{ID: p.id, Origin: p.origin, Key: raw, Busy: p.answered, Queued: len(h.queue) - 1})
}

func (h *hostKeys) enqueue(p *hostKeyPrompt) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	p.id = strconv.Itoa(h.seq)
	if p.origin != "git" {
		for _, q := range h.queue {
			if q.origin != "git" {
				return false // one connection prompt at a time
			}
		}
	}
	h.queue = append(h.queue, p)
	if len(h.queue) == 1 {
		h.publishLocked()
	}
	if p.done != nil {
		go func() {
			<-p.done
			h.remove(p.id)
		}()
	}
	return true
}

func (h *hostKeys) remove(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, p := range h.queue {
		if p.id == id {
			h.queue = append(h.queue[:i], h.queue[i+1:]...)
			h.publishLocked()
			return
		}
	}
}

// forget lets url's rejected keys be asked about again.
func (h *hostKeys) forget(url string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k := range h.declined {
		if k == url || len(k) > len(url) && k[:len(url)+1] == url+"|" {
			delete(h.declined, k)
		}
	}
}

// offer raises err's unknown host key, if it carries one for url. origin
// "connect" respects earlier rejections. then runs once the key is trusted.
func (h *hostKeys) offer(origin, url string, err error, then func()) bool {
	key := fleetclient.UnknownSSHHostKey(err)
	if key == nil || len(key.GetKeys()) == 0 || (key.GetUrl() != "" && key.GetUrl() != url) {
		return false
	}
	h.mu.Lock()
	declined := h.declined[declineKey(url, key)]
	h.mu.Unlock()
	if origin == "connect" && declined {
		return false
	}
	p := &hostKeyPrompt{origin: origin, key: key}
	p.answer = func(line string) { h.trust(p, url, line, then) }
	return h.enqueue(p)
}

// offerConnect raises the unknown host key the current ssh:// endpoint's dial
// failed on.
func (h *hostKeys) offerConnect(gen int, err error) {
	url := endpointKey()
	if !fleetclient.IsSSHURL(url) || gen != h.b.link.generation() {
		return
	}
	h.offer("connect", url, err, nil)
}

func (h *hostKeys) trust(p *hostKeyPrompt, url, line string, then func()) {
	name := p.key.GetName()
	if line == "" {
		h.mu.Lock()
		h.declined[declineKey(url, p.key)] = true
		h.mu.Unlock()
		h.remove(p.id)
		if p.origin == "add" {
			h.b.Notify("warning", "Host key rejected — %s was not added", name)
		} else {
			h.b.Notify("warning", "Host key rejected — not connecting to %s", name)
		}
		h.b.svc.armada.setStatus(url, "error", "host key rejected")
		return
	}
	h.mu.Lock()
	h.publishLocked()
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.b.ctx, fleetclient.SSHResolveTimeout+15*time.Second)
	defer cancel()
	err := fleetclient.TrustSSHHostKey(ctx, url, line)
	h.remove(p.id)
	if err != nil {
		if h.offer(p.origin, url, err, then) {
			return
		}
		why := tui.PingErrorText(url, err)
		h.b.svc.armada.setStatus(url, "error", why)
		h.b.Notify("error", "Couldn't trust the host key and connect: %s", why)
		return
	}
	h.forget(url)
	h.b.svc.armada.setStatus(url, "connected", "")
	if then != nil {
		then()
	}
	if endpointKey() == url {
		h.b.link.reconnect()
		h.b.Notify("success", "Host key trusted — connecting to %s…", name)
	} else if then == nil {
		h.b.Notify("success", "Host key trusted")
	}
}

// gitPrompt answers the daemon's questions about git servers' host keys for
// the connection of generation gen.
func (h *hostKeys) gitPrompt(gen int) fleetclient.GitHostKeyPrompt {
	return func(ctx context.Context, key *fleetgrpc.UnknownSSHHostKey) string {
		if gen != h.b.link.generation() || len(key.GetKeys()) == 0 {
			return ""
		}
		answered := make(chan string, 1)
		p := &hostKeyPrompt{origin: "git", key: key, done: ctx.Done()}
		p.answer = func(line string) {
			h.remove(p.id)
			select {
			case answered <- line:
			default:
			}
			if line == "" {
				h.b.Notify("warning", "Git host key rejected — clone cancelled")
			} else {
				h.b.Notify("info", "Saving the git host key on the fleet host and retrying the clone…")
			}
		}
		if !h.enqueue(p) {
			return ""
		}
		select {
		case line := <-answered:
			return line
		case <-ctx.Done():
			return ""
		}
	}
}

// respond is the user's decision on prompt id.
func (h *hostKeys) respond(id string, accept bool) error {
	h.mu.Lock()
	if len(h.queue) == 0 || h.queue[0].id != id || h.queue[0].answered {
		h.mu.Unlock()
		return fmt.Errorf("that host key prompt is no longer open")
	}
	p := h.queue[0]
	p.answered = true
	h.mu.Unlock()
	line := ""
	if accept {
		line = p.key.GetKeys()[0].GetKnownHostsLine()
	}
	go p.answer(line)
	return nil
}
