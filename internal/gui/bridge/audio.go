package bridge

import (
	"context"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/agentfwd"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/BenjaminBenetti/fleet-man/internal/mic"
	"github.com/BenjaminBenetti/fleet-man/internal/output"
)

// provider runs one client-side stream (the microphone, the speakers, the
// ssh-agent relay) while it is wanted, restarting it when it is wanted again
// after it ended on its own.
type provider struct {
	ctx context.Context
	run func(ctx context.Context, gen int)

	mu     sync.Mutex
	cancel context.CancelFunc
	gen    int
	target string
	wg     sync.WaitGroup
}

// sync converges the provider: running for target iff want.
func (p *provider) sync(want bool, target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil && (!want || p.target != target) {
		p.cancel()
		p.cancel = nil
	}
	if !want || p.cancel != nil || p.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.cancel = cancel
	p.target = target
	p.gen++
	gen := p.gen
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer cancel()
		p.run(ctx, gen)
		p.mu.Lock()
		if p.gen == gen {
			p.cancel = nil
		}
		p.mu.Unlock()
	}()
}

func (p *provider) current(gen int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen == gen
}

// latest returns a report function that never blocks: one goroutine delivers
// the newest value. A provider's loop closes the microphone, so nothing it
// calls may wait for a renderer.
func latest[T any](deliver func(T)) (report func(T), flush func()) {
	box := make(chan T, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for v := range box {
			deliver(v)
		}
	}()
	var mu sync.Mutex
	closed := false
	report = func(v T) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		for {
			select {
			case box <- v:
				return
			default:
			}
			select {
			case <-box:
			default:
			}
		}
	}
	flush = func() {
		mu.Lock()
		closed = true
		close(box)
		mu.Unlock()
		<-done
	}
	return report, flush
}

// dialRetry dials the current daemon until it answers or ctx ends.
func dialRetry(ctx context.Context, failed func()) *fleetclient.Conn {
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		conn, err := fleetclient.Dial(ctx)
		if err == nil {
			return conn
		}
		failed()
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
	return nil
}

// audio is this machine's side of the virtual microphone and speakers.
type audio struct {
	b   *Bridge
	mic *provider
	out *provider
}

// micStatus is the microphone's condition as the renderer shows it.
type micStatus struct {
	State      string   `json:"state"`
	Instances  []string `json:"instances"`
	Detail     string   `json:"detail,omitempty"`
	FellBack   bool     `json:"fellBack,omitempty"`
	StandInFor string   `json:"standInFor,omitempty"`
}

var micStates = map[mic.State]string{
	mic.StateConnecting:  "connecting",
	mic.StateIdle:        "idle",
	mic.StateLive:        "live",
	mic.StateError:       "error",
	mic.StateUnsupported: "unsupported",
	mic.StateDisabled:    "disabled",
}

func newAudio(b *Bridge, ctx context.Context) *audio {
	a := &audio{b: b}
	a.mic = &provider{ctx: ctx, run: a.runMic}
	a.out = &provider{ctx: ctx, run: a.runOutput}
	return a
}

// sync converges both streams on cfg; nil (no daemon settled yet) stops them.
func (a *audio) sync(cfg *fleetgrpc.Config) {
	target := endpointKey()
	a.mic.sync(cfg.GetMic().GetEnabled(), target)
	if !cfg.GetOutput().GetEnabled() {
		a.b.Retain("outputStatus", map[string]string{"detail": ""})
	}
	a.out.sync(cfg.GetOutput().GetEnabled(), target)
}

// wait gives a closing microphone a moment to let go of the device.
func (a *audio) wait(d time.Duration) {
	done := make(chan struct{})
	go func() {
		a.mic.wg.Wait()
		a.out.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
}

func (a *audio) runMic(ctx context.Context, gen int) {
	report, flush := latest(func(st mic.Status) {
		if !a.mic.current(gen) {
			return
		}
		a.b.Retain("micStatus", micStatus{
			State: micStates[st.State], Instances: st.Instances, Detail: st.Detail,
			FellBack: st.FellBack, StandInFor: st.StandInFor,
		})
	})
	defer flush()
	defer func() {
		if ctx.Err() != nil {
			report(mic.Status{State: mic.StateConnecting})
		}
	}()
	// A machine that cannot record must not attach: attaching makes it the
	// daemon's active provider, silencing a working one elsewhere.
	if err := mic.Unavailable(); err != nil {
		report(mic.Status{State: mic.StateError, Detail: mic.Describe(err)})
		return
	}
	conn := dialRetry(ctx, func() { report(mic.Status{State: mic.StateConnecting}) })
	if conn == nil {
		return
	}
	defer conn.Close()
	mic.Run(ctx, conn.Service(), "", report)
}

func (a *audio) runOutput(ctx context.Context, gen int) {
	report, flush := latest(func(st output.Status) {
		if a.out.current(gen) && ctx.Err() == nil {
			a.b.Retain("outputStatus", map[string]string{"detail": st.Detail})
		}
	})
	defer flush()
	conn := dialRetry(ctx, func() { report(output.Status{Detail: "connecting to daemon"}) })
	if conn == nil {
		return
	}
	defer conn.Close()
	output.Run(ctx, conn.Service(), report)
}

// agentProvider serves this machine's ssh-agent to the remote the GUI is
// connected to, while its armada entry says so.
type agentProvider struct {
	b *Bridge
	p *provider
}

var agentStates = map[agentfwd.State]string{
	agentfwd.StateConnecting:  "connecting",
	agentfwd.StateActive:      "active",
	agentfwd.StateStandby:     "standby",
	agentfwd.StateNoAgent:     "noAgent",
	agentfwd.StateUnsupported: "unsupported",
	agentfwd.StateRefused:     "refused",
}

func newAgentProvider(b *Bridge, ctx context.Context) *agentProvider {
	a := &agentProvider{b: b}
	a.p = &provider{ctx: ctx, run: a.run}
	return a
}

func (a *agentProvider) sync() {
	target := a.b.svc.armada.agentTarget()
	if target == "" {
		a.b.Retain("agentStatus", map[string]any{"state": ""})
	}
	a.p.sync(target != "", target)
}

func (a *agentProvider) run(ctx context.Context, gen int) {
	target := endpointKey()
	report, flush := latest(func(st agentfwd.Status) {
		if a.p.current(gen) {
			a.b.Retain("agentStatus", map[string]any{"state": agentStates[st.State], "uses": st.Uses, "detail": st.Detail})
		}
	})
	defer flush()
	// Dial re-reads the endpoint, which a switch rewrites just before it
	// cancels this provider: never serve (or spawn) any daemon but the one the
	// agent was offered to.
	conn := dialRetry(ctx, func() { report(agentfwd.Status{State: agentfwd.StateConnecting}) })
	if conn == nil {
		return
	}
	defer conn.Close()
	if endpointKey() != target || ctx.Err() != nil {
		return
	}
	agentfwd.Run(ctx, conn.Service(), "gui", report)
}
