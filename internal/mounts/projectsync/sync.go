// Package projectsync reconciles a single checkout with private fleetd state.
// All backends use the configured exec user and cwd, including copy-tier pods.
package projectsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
	ps "github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

var errTransport = errors.New("project settings helper unavailable; check the mount and staged Fleet version")

func Enabled(f *fleet.Fleet, b backend.Capabilities) bool {
	return f != nil && f.Settings.ClaudeCodeMount && b.SupportsSharedMounts()
}

func ForFleet(ctx context.Context, name string, b backend.Backend, ws string) error {
	st, err := state.Load()
	if err != nil {
		return err
	}
	return Sync(ctx, st.Fleets[name], b, ws)
}

func Sync(ctx context.Context, f *fleet.Fleet, b backend.Backend, ws string) error {
	return syncCheckout(ctx, f, b, ws, false)
}

// BeforeRemoval checkpoints valid held data outside the workspace before a
// rebuild or teardown can remove the only local copy.
func BeforeRemoval(ctx context.Context, f *fleet.Fleet, b backend.Backend, ws string) error {
	return syncCheckout(ctx, f, b, ws, true)
}

func syncCheckout(ctx context.Context, f *fleet.Fleet, b backend.Backend, ws string, checkpoint bool) error {
	if !Enabled(f, b) {
		return nil
	}
	if f.Name == "" || f.Remote == "" || ws == "" {
		return ps.ErrScope
	}
	project := ps.Hash([]byte(f.Name + "\x00" + f.Remote))
	dir := filepath.Join(state.FleetDir(), "project-settings", project)
	return reconcile(ctx, dir, project, checkpoint, func(ctx context.Context, req ps.Request) (ps.Reply, error) {
		return exchange(ctx, b, ws, req)
	})
}

type peer func(context.Context, ps.Request) (ps.Reply, error)

func reconcile(ctx context.Context, dir, project string, checkpoint bool, call peer) error {
	req := ps.Request{Project: project}
	reply, err := call(ctx, req)
	s := reply.Snapshot
	if err == nil && (s == nil || !ps.ValidHash(s.Scope)) {
		err = errTransport
	}
	if err != nil {
		if checkpoint {
			return fmt.Errorf("could not inspect checkout; no recovery copy made by this pass: %w", err)
		}
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, s.Scope+".json")
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Provision, stop and the daemon pass can overlap. Serialize the
	// decision and acknowledgement across all of them, including processes.
	lockCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-lockCtx.Done():
			return lockCtx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	head := ps.Revision{Data: []byte("{}")}
	f, err := os.Open(path)
	switch {
	case err == nil:
		head = ps.Revision{}
		raw, err := ps.ReadBounded(f, ps.MaxMessage)
		f.Close()
		if err != nil || json.Unmarshal(raw, &head) != nil || head.Number == 0 || !ps.ValidDocument(head.Data) {
			return errors.New("invalid canonical settings; restore from backup")
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	next, err := ps.Next(*s, head)
	if s.Common.Revision > head.Number {
		err = ps.ErrConflict
	}
	if err != nil {
		if checkpoint && s.Kind != "missing" && ps.ValidDocument(s.Data) {
			// Content addressing deduplicates repeated lifecycle requests.
			// Ordinary polling never accumulates recovery history.
			recovery := filepath.Join(dir, s.Scope+"-"+ps.Hash(s.Data)+".recovery")
			if saveErr := atomicfile.Write(recovery, s.Data, 0600); saveErr != nil {
				return fmt.Errorf("%w; checkpoint: %v", err, saveErr)
			}
			err = fmt.Errorf("%w; local settings saved at %s", err, recovery)
		}
		// Old backings had no repository or declaration fingerprint. Preserve
		// their contents where they were already visible, even when they
		// cannot safely seed a new checkout.
		if s.Kind == "legacy" && (errors.Is(err, ps.ErrLegacy) || errors.Is(err, ps.ErrConflict)) {
			req.Expect, req.Data, req.Detach = s.Fingerprint(), s.Data, true
			if _, detachErr := call(ctx, req); detachErr != nil {
				return detachErr
			}
		}
		return err
	}
	if next.Number != head.Number {
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err := atomicfile.Write(path, raw, 0600); err != nil {
			return err
		}
	}
	if !s.Refresh && s.Kind == "regular" && bytes.Equal(s.Data, next.Data) && s.Common == (ps.Common{Scope: s.Scope, Revision: next.Number, Digest: ps.Hash(next.Data)}) {
		return nil
	}
	req.Expect, req.Revision, req.Data = s.Fingerprint(), next.Number, next.Data
	_, err = call(ctx, req)
	return err
}

// Keep settings off argv and stderr, cap output even for a mismatched binary,
// and reap the exec on shutdown or timeout. Never reflect raw peer errors.
func exchange(ctx context.Context, b backend.Backend, ws string, req ps.Request) (ps.Reply, error) {
	var reply ps.Reply
	raw, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := b.ExecCommandQuiet(ws, []string{fleetlaunch.RemotePath, "project-settings"})
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stderr = io.Discard
	var out bytes.Buffer
	cmd.Stdout = ps.LimitOutput(&out, ps.MaxMessage)
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return reply, errTransport
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
		return reply, ctx.Err()
	case err := <-done:
		if err != nil {
			return reply, errTransport
		}
	}
	if json.Unmarshal(out.Bytes(), &reply) != nil {
		return reply, errTransport
	}
	if reply.Problem != "" {
		for _, safe := range []error{ps.ErrAtomic, ps.ErrScope, ps.ErrPath, ps.ErrIgnore, ps.ErrJSON, ps.ErrChanged, ps.ErrLegacy, ps.ErrLocation, ps.ErrConflict} {
			if reply.Problem == safe.Error() {
				return reply, safe
			}
		}
		return reply, errTransport
	}
	return reply, nil
}
