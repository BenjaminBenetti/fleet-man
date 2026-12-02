package bridge

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
)

// tmux.go installs tmux in an instance once, before what needs it runs. Each
// attach and each session script installs it too when it is missing, but the
// panes of a session that comes back attach together, and all but one of
// their installs lose the race for the package manager's lock.

// tmuxInstallTimeout bounds the one-time install, and the session scripts
// that may do it: a package index update on a slow mirror takes minutes.
const tmuxInstallTimeout = 10 * time.Minute

// tmuxInstall is one check, and the install it may need, that the callers for
// an instance share.
type tmuxInstall struct {
	// installing is closed once tmux was found missing and is being installed.
	installing chan struct{}
	done       chan struct{}
	err        error
}

type tmuxInstalls struct {
	mu      sync.Mutex
	running map[string]*tmuxInstall
}

// ensureTmux returns once tmux runs in the instance, installing it when it is
// missing. Callers for the same instance share one check and one install;
// installing runs, once, when the install starts. The install goes on when ctx
// ends, for the callers that come after.
func (b *Bridge) ensureTmux(ctx context.Context, ref instanceRef, installing func()) error {
	key := currentEndpoint().Key + "\x00" + ref.key()
	b.tmux.mu.Lock()
	in := b.tmux.running[key]
	if in == nil {
		in = &tmuxInstall{installing: make(chan struct{}), done: make(chan struct{})}
		if b.tmux.running == nil {
			b.tmux.running = map[string]*tmuxInstall{}
		}
		b.tmux.running[key] = in
		go b.installTmux(key, ref, in)
	}
	b.tmux.mu.Unlock()
	select {
	case <-in.done:
		return in.err
	case <-in.installing:
	case <-ctx.Done():
		return ctx.Err()
	}
	if installing != nil {
		installing()
	}
	select {
	case <-in.done:
		return in.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Bridge) installTmux(key string, ref instanceRef, in *tmuxInstall) {
	defer func() {
		b.tmux.mu.Lock()
		delete(b.tmux.running, key)
		b.tmux.mu.Unlock()
		close(in.done)
	}()
	out, err := b.runScript(b.ctx, ref, `command -v tmux >/dev/null 2>&1 && echo yes || echo no`)
	if err != nil {
		in.err = err
		return
	}
	if strings.TrimSpace(out) == "yes" {
		return
	}
	close(in.installing)
	b.logf("gui: installing tmux in %s", ref.key())
	_, in.err = b.runScriptWithin(b.ctx, ref, dotfiles.TmuxEnsureInstalled+`command -v tmux >/dev/null 2>&1 || { echo "tmux is missing and could not be installed"; exit 1; }`, tmuxInstallTimeout)
}

func (b *Bridge) registerTmux() {
	// tmux.ensure returns once tmux runs in the instance, with an event when it
	// has to be installed first.
	b.onStream("tmux.ensure", func(c *Call, raw json.RawMessage) error {
		var p instanceRef
		if err := bind(raw, &p); err != nil {
			return err
		}
		return b.ensureTmux(c.ctx, p, func() { _ = c.Emit(map[string]bool{"installing": true}) })
	})
}
