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
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
	ps "github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
	"github.com/BenjaminBenetti/fleet-man/internal/sharesync"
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
	stageErr := ensureHelper(b, ws)
	err := reconcile(ctx, dir, project, checkpoint, func(ctx context.Context, req ps.Request) (ps.Reply, error) {
		return exchange(ctx, b, ws, req)
	})
	if errors.Is(err, errTransport) {
		// Check the helper again next time: the container may be new.
		staged.Delete(ws)
		if stageErr != nil {
			return fmt.Errorf("%w (staging Fleet: %v)", err, stageErr)
		}
	}
	return err
}

// staged holds the workspaces whose staged Fleet binary this daemon checked:
// the helper is that binary, and one from before project sync (or from
// another version) has no helper or another protocol.
var staged sync.Map

// ensureHelper stages this daemon's Fleet binary in the instance, once per
// workspace while the daemon runs, so an instance from an older Fleet joins.
func ensureHelper(b backend.Backend, ws string) error {
	if _, ok := staged.Load(ws); ok {
		return nil
	}
	if _, err := fleetlaunch.EnsureFresh(b, ws, nil); err != nil {
		return err
	}
	staged.Store(ws, struct{}{})
	return nil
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
	base := readBase(dir, s.Scope, s.Common.Digest)
	next, err := ps.Next(*s, head, base, sharesync.MergeJSON3)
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
		if err := writeBase(dir, s.Scope, next); err != nil {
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

// keptBases is how many published revisions a scope keeps as merge bases: a
// checkout further behind merges without one, keeping what either side has.
const keptBases = 32

func baseDir(dir, scope string) string { return filepath.Join(dir, scope+".bases") }

// readBase is the content of the revision a checkout last installed, by its
// digest, or nil when it is no longer kept.
func readBase(dir, scope, digest string) []byte {
	if digest == ps.Hash([]byte("{}")) {
		return []byte("{}")
	}
	if !ps.ValidHash(digest) {
		return nil
	}
	names, _ := filepath.Glob(filepath.Join(baseDir(dir, scope), "*-"+digest))
	for _, name := range names {
		if b, err := os.ReadFile(name); err == nil && ps.Hash(b) == digest {
			return b
		}
	}
	return nil
}

// writeBase keeps a published revision's content for later merges, named by
// its number and digest, and drops the oldest beyond keptBases.
func writeBase(dir, scope string, rev ps.Revision) error {
	bases := baseDir(dir, scope)
	if err := os.MkdirAll(bases, 0700); err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(bases, fmt.Sprintf("%020d-%s", rev.Number, ps.Hash(rev.Data))), rev.Data, 0600); err != nil {
		return err
	}
	names, err := filepath.Glob(filepath.Join(bases, "*-*"))
	if err != nil || len(names) <= keptBases {
		return nil
	}
	slices.Sort(names)
	for _, name := range names[:len(names)-keptBases] {
		_ = os.Remove(name)
	}
	return nil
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
		for _, safe := range []error{ps.ErrAtomic, ps.ErrScope, ps.ErrPath, ps.ErrIgnore, ps.ErrJSON, ps.ErrChanged, ps.ErrLegacy, ps.ErrLocation} {
			if reply.Problem == safe.Error() {
				return reply, safe
			}
		}
		return reply, errTransport
	}
	return reply, nil
}
