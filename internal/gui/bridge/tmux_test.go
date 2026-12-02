package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// instanceShell stands in for an instance's shell: tmux is there once an
// install ran, which takes a moment, unless installs fail.
type instanceShell struct {
	has      atomic.Bool
	fails    atomic.Bool
	installs atomic.Int32
}

func (sh *instanceShell) run(argv []string) (string, int) {
	script := argv[len(argv)-1]
	if strings.Contains(script, "apt-get") {
		sh.installs.Add(1)
		time.Sleep(150 * time.Millisecond)
		if sh.fails.Load() {
			return "==> Installing tmux...\nERROR: failed to install tmux\ntmux is missing and could not be installed\n", 1
		}
		sh.has.Store(true)
		return "==> Installing tmux...\n", 0
	}
	if strings.HasPrefix(script, "command -v tmux") {
		if sh.has.Load() {
			return "yes\n", 0
		}
		return "no\n", 0
	}
	return "", 0
}

func startShell(t *testing.T) (*Bridge, *instanceShell, string) {
	t.Helper()
	d := startDaemon(t)
	sh := &instanceShell{}
	d.mu.Lock()
	d.exec = sh.run
	d.mu.Unlock()
	b, url := startBridge(t)
	return b, sh, url
}

// The panes of a session that comes back attach together: they share one
// install instead of racing for the package manager.
func TestEnsureTmuxInstallsOnceForEveryone(t *testing.T) {
	b, sh, _ := startShell(t)
	ref := instanceRef{Fleet: "alpha", Instance: "one"}
	var told atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- b.ensureTmux(context.Background(), ref, func() { told.Add(1) })
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("ensureTmux: %v", err)
		}
	}
	if n := sh.installs.Load(); n != 1 {
		t.Errorf("installs = %d, want 1", n)
	}
	if n := told.Load(); n == 0 {
		t.Error("no caller was told of the install")
	}
	// Once it is there, a check is all.
	told.Store(0)
	if err := b.ensureTmux(context.Background(), ref, func() { told.Add(1) }); err != nil {
		t.Fatal(err)
	}
	if sh.installs.Load() != 1 || told.Load() != 0 {
		t.Errorf("after the install: installs = %d, told = %d; want 1, 0", sh.installs.Load(), told.Load())
	}
}

func TestEnsureTmuxSaysWhyItFailed(t *testing.T) {
	b, sh, _ := startShell(t)
	sh.fails.Store(true)
	ref := instanceRef{Fleet: "alpha", Instance: "one"}
	err := b.ensureTmux(context.Background(), ref, nil)
	if err == nil || !strings.Contains(err.Error(), "could not be installed") {
		t.Fatalf("err = %v, want the reason", err)
	}
	// A failure is not kept: the next caller tries again.
	sh.fails.Store(false)
	if err := b.ensureTmux(context.Background(), ref, nil); err != nil {
		t.Fatalf("second try: %v", err)
	}
	if n := sh.installs.Load(); n != 2 {
		t.Errorf("installs = %d, want 2", n)
	}
}

// A caller that gives up leaves the install running for those after it.
func TestEnsureTmuxOutlivesItsCaller(t *testing.T) {
	b, sh, _ := startShell(t)
	ref := instanceRef{Fleet: "alpha", Instance: "one"}
	ctx, cancel := context.WithCancel(context.Background())
	err := b.ensureTmux(ctx, ref, cancel)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if err := b.ensureTmux(context.Background(), ref, nil); err != nil {
		t.Fatal(err)
	}
	if n := sh.installs.Load(); n != 1 {
		t.Errorf("installs = %d, want 1", n)
	}
}

func TestTmuxEnsureMethod(t *testing.T) {
	b, _, url := startShell(t)
	c := dial(t, b, url)
	id := c.start("tmux.ensure", map[string]string{"fleet": "alpha", "instance": "one"})
	var events []string
	for {
		f := c.reply(id)
		if f.Error != nil {
			t.Fatalf("tmux.ensure: %v", f.Error)
		}
		if f.Event != nil {
			events = append(events, string(f.Event))
			continue
		}
		break
	}
	if len(events) != 1 {
		t.Fatalf("events = %v, want one", events)
	}
	var ev struct{ Installing bool }
	if err := json.Unmarshal([]byte(events[0]), &ev); err != nil || !ev.Installing {
		t.Errorf("event = %s, want installing", events[0])
	}
}
