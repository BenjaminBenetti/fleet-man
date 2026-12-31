package appview

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"google.golang.org/protobuf/proto"
)

func logKey(c container) string { return c.ID + "@" + strconv.FormatInt(c.Started.UnixNano(), 10) }

func isLive(n *fleetgrpc.AppNode) bool {
	return n.Status == "running" || n.Status == "starting" || n.Status == "unhealthy"
}

// A recreate can briefly give a replica two containers. Discovery hands
// these to us newest first. Use one per slot, irrespective of renames.
func replicas(all []container, want uint32) (*fleetgrpc.AppNode, target) {
	var current []container
	seen := make(map[string]bool)
	for _, c := range all {
		if c.Number != "" && seen[c.Number] {
			continue
		}
		seen[c.Number] = true
		c.Target.Key = logKey(c)
		current = append(current, c)
	}
	if len(current) == 1 && want <= 1 {
		return proto.CloneOf(current[0].Node), current[0].Target
	}
	slices.SortFunc(current, func(a, b container) int {
		return cmp.Or(strings.Compare(a.Number, b.Number), strings.Compare(a.ID, b.ID))
	})
	rank := map[string]int{"failing": 5, "unhealthy": 4, "starting": 3, "running": 2, "stopped": 1}
	worst := slices.MaxFunc(current, func(a, b container) int { return rank[a.Node.Status] - rank[b.Node.Status] })
	n := proto.CloneOf(worst.Node)
	n.Replicas = &fleetgrpc.AppReplicas{Want: max(want, uint32(len(current)))}
	n.Cpu, n.Memory, n.Restarts, n.Shell, n.Actions = nil, nil, nil, nil, nil
	n.Forwardable, n.ActionToken = nil, ""
	var keys []string
	for _, c := range current {
		m := c.Node
		if n.Kind == "worker" && m.Kind != "worker" {
			n.Kind = "service"
		}
		keys = append(keys, c.Target.Key)
		if m.Status == "running" {
			n.Replicas.Ready++
		}
		if n.Shell == nil {
			n.Shell = m.Shell
		}
		if m.Cpu != nil {
			n.Cpu = proto.Float64(n.GetCpu() + m.GetCpu())
		}
		if m.Memory != nil {
			n.Memory = proto.Uint64(n.GetMemory() + m.GetMemory())
		}
		if m.Restarts != nil {
			n.Restarts = proto.Uint32(n.GetRestarts() + m.GetRestarts())
		}
		n.Ports = append(n.Ports, m.Ports...)
		n.Published = append(n.Published, m.Published...)
		n.Forwardable = append(n.Forwardable, m.Forwardable...)
		n.Actions = append(n.Actions, m.Actions...)
	}
	slices.Sort(n.Ports)
	n.Ports = slices.Compact(n.Ports)
	slices.Sort(n.Published)
	n.Published = slices.Compact(n.Published)
	if len(n.Forwardable) > 0 {
		slices.Sort(n.Forwardable)
		n.Forwardable = slices.Compact(n.Forwardable)
		n.ActionToken = actionToken(keys...)
	}
	slices.Sort(n.Actions)
	n.Actions = slices.Compact(n.Actions)
	// Compose CLI scale overrides leave the configured count unchanged.
	// Only a non-running container is evidence of a degraded service.
	if n.Status == "running" && n.Replicas.Ready < uint32(len(current)) {
		n.Status, n.Reason = "unhealthy", "Some replicas are not running"
		n.Since = nil
		for _, c := range current {
			if m := c.Node; m.Status == "stopped" && m.Since != nil && (n.Since == nil || m.GetSince() < n.GetSince()) {
				n.Since = m.Since
			}
		}
	}
	return n, target{
		Key: strings.Join(keys, ","),
		Forward: func(ctx context.Context, port uint32, ready func(uint32)) error {
			for _, c := range current {
				if c.Target.Forward != nil && slices.Contains(c.Node.Forwardable, port) {
					return c.Target.Forward(ctx, port, ready)
				}
			}
			return errors.New("no replica has that port")
		},
		Action: func(ctx context.Context, action string) error {
			for _, c := range current {
				if c.Target.Action != nil && slices.Contains(c.Node.Actions, action) {
					if err := c.Target.Action(ctx, action); err != nil {
						return err
					}
				}
			}
			return nil
		},
		Logs: func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error {
			var wg sync.WaitGroup
			errs := make(chan error, len(current))
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			for _, c := range current {
				if c.Target.Logs != nil {
					wg.Go(func() {
						if err := c.Target.Logs(ctx, tail, follow, emit); err != nil {
							errs <- err
							cancel()
						}
					})
				}
			}
			wg.Wait()
			close(errs)
			if err := <-errs; err != nil {
				return errors.New("could not read all replica logs")
			}
			return nil
		},
	}
}
