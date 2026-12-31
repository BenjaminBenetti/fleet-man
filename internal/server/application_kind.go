package server

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Corrections belong to the user, not either discovery source. Keys are
// stable service/workload IDs, already namespaced by cluster or engine.
type applicationKind struct{ Kind, Product string }
type applicationCorrections struct {
	Created time.Time
	Items   map[string]applicationKind
}

func (w *applicationWatch) correctionsPath() string {
	return filepath.Join(state.ApplicationDir(w.key.fleet, w.key.instance), "corrections.json")
}

func (w *applicationWatch) loadCorrections() {
	h := w.hub
	h.memoryMu.Lock()
	defer h.memoryMu.Unlock()
	var saved applicationCorrections
	data, err := os.ReadFile(w.correctionsPath())
	if err != nil || len(data) > appview.MaxHistory || json.Unmarshal(data, &saved) != nil || !saved.Created.Equal(w.inst.CreatedAt) {
		return
	}
	maps.DeleteFunc(saved.Items, func(_ string, k applicationKind) bool {
		return k.Kind == "" || !appview.ValidCorrection(k.Kind, k.Product)
	})
	h.mu.Lock()
	w.corrections = saved.Items
	h.mu.Unlock()
}

// Never change the source snapshot. Resetting a correction immediately
// reveals the latest automatic classification, including changes since
// the user made the correction.
func (w *applicationWatch) corrected(v *appview.View) *appview.View {
	if len(w.corrections) == 0 {
		return v
	}
	out := v.Clone()
	for id, k := range w.corrections {
		n := v.Nodes[id]
		if n == nil {
			continue
		}
		n = proto.CloneOf(n)
		n.Kind, n.Product, n.Corrected = k.Kind, k.Product, true
		if k.Product != "" {
			n.Runtime = ""
		}
		out.Nodes[id] = n
	}
	return out
}

func (s *service) setApplicationKind(ctx context.Context, req *fleetgrpc.ApplicationActionRequest) error {
	if !appview.ValidCorrection(req.Kind, req.Product) {
		return status.Error(codes.InvalidArgument, "Unknown application type or product.")
	}
	key := applicationKey{req.Fleet, req.Instance}
	inst, err := resolveServerInstance(key.fleet, key.instance)
	if err != nil {
		return err
	}

	// Serialize competing edits, including writes from a retiring watch.
	// Do not block map updates on disk I/O.
	h := s.applications
	h.memoryMu.Lock()
	defer h.memoryMu.Unlock()
	h.mu.Lock()
	w := h.watches[key]
	cmd := appview.Command{Op: "action", Action: "set-kind", Target: req.Target, ActionToken: req.ActionToken}
	if w == nil || !w.matches(inst) || w.ctx.Err() != nil || !w.view.AllowsCommand(cmd) {
		h.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "This service is no longer available.")
	}
	next := maps.Clone(w.corrections)
	h.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if next == nil {
		next = make(map[string]applicationKind)
	}
	if req.Kind == "" {
		delete(next, req.Target)
	} else {
		next[req.Target] = applicationKind{req.Kind, req.Product}
	}

	path := w.correctionsPath()
	if len(next) == 0 {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		data, encodeErr := json.Marshal(applicationCorrections{w.inst.CreatedAt, next})
		if encodeErr != nil {
			return status.Error(codes.Internal, "Could not save the application type.")
		}
		if len(data) > appview.MaxHistory {
			return status.Error(codes.ResourceExhausted, "Too many saved application types.")
		}
		if err = os.MkdirAll(filepath.Dir(path), 0700); err == nil {
			err = atomicfile.Write(path, data, 0600)
		}
	}
	if err != nil {
		return status.Error(codes.Internal, "Could not save the application type.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if w.ctx.Err() == nil {
		w.corrections = next
		w.publishLocked()
	}
	return nil
}
