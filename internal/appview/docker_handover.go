package appview

import (
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

// Recheck ownership before any change to the receiver. A name or an
// address can be reused by the user or by another observer.
func (s *tapSession) endpoint(ctx context.Context) (n dockerNetwork, paused bool) {
	var i struct {
		dockerMeta
		Config     struct{ Labels map[string]string }
		State      struct{ Paused, Running bool }
		HostConfig struct{ AutoRemove bool }
	}
	if s.api.get(ctx, "/containers/"+s.id+"/json", &i) != nil || i.ID != s.id || s.token == "" ||
		i.Config.Labels[tapLabel] != s.token || !i.HostConfig.AutoRemove || !i.State.Running {
		return dockerNetwork{}, false
	}
	return i.NetworkSettings.Networks[s.network], i.State.Paused
}

// Docker cannot edit an endpoint's aliases in place. Once the helper has
// shut down its HTTP servers, release the name and give the real collector
// first claim on the address. Never displace another endpoint or substitute
// a new address if the original one is no longer available.
func (s *tapSession) rejoin(ctx context.Context, until time.Time, detached func() error) bool {
	ctx, cancel := context.WithTimeout(ctx, tap.Lease/3)
	defer cancel()
	old, paused := s.endpoint(ctx)
	if paused || old.NetworkID != s.mode || !old.named(s.alias) || len(s.local) == 0 || !slices.Equal(old.addresses(), s.local) {
		return false
	}
	if s.api.leaveNetwork(ctx, s.mode, s.id) != nil || detached() != nil {
		return false
	}
	// Keep the approval if this helper expires while Docker reconnects
	// it. A replacement still has to pass the same endpoint checks.
	s.route = s.approved(ctx, until)
	return s.route != nil && s.attachRelay(ctx)
}

func (s *tapSession) approved(ctx context.Context, until time.Time) *tap.Drain {
	select {
	case <-ctx.Done():
		return nil
	case target := <-s.target:
		for _, ip := range s.local {
			if slices.Contains(target, ip) {
				// A collector that inherited every old address needs no
				// relay. Partial reuse can still strand the other family.
				s.reused = !slices.ContainsFunc(s.local, func(ip netip.Addr) bool { return !slices.Contains(target, ip) })
				return nil
			}
		}
		if len(s.local) == 0 || len(target) == 0 || !until.After(time.Now()) {
			return nil
		}
		return &tap.Drain{Alias: s.alias, Resolver: s.resolver, Local: s.local, Target: target, Until: until}
	}
}

func (s *tapSession) attachRelay(ctx context.Context) bool {
	if ctx.Err() != nil || !s.route.Until.After(time.Now()) || s.api.connectTap(ctx, s.mode, s.id, drainEndpoint(s.local)) != nil {
		return false
	}
	return s.relayAttached(ctx)
}

func (s *tapSession) relayAttached(ctx context.Context) bool {
	now, paused := s.endpoint(ctx)
	return s.route.Until.After(time.Now()) && !paused && now.NetworkID == s.mode && !now.named(s.alias) && slices.Equal(now.addresses(), s.local)
}

func drainEndpoint(ips []netip.Addr) map[string]any {
	ipam := make(map[string]string)
	for _, ip := range ips {
		key := "IPv4Address"
		if ip.Is6() {
			key = "IPv6Address"
		}
		ipam[key] = ip.String()
	}
	return map[string]any{"IPAMConfig": ipam}
}

// A paused relay is the only process with both ends of each open
// connection. Wake our own relay once so clients need not lose in-flight
// exports. The lease and cutoff do not move. Hung relays still get removed.
func (s *tapSession) wakeReceiver(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	n, paused := s.endpoint(ctx)
	if n.NetworkID != s.mode {
		return false
	}
	if s.route == nil {
		if !n.named(s.alias) {
			return false
		}
	} else if !s.route.Until.After(time.Now()) || n.named(s.alias) || !slices.Equal(n.addresses(), s.route.Local) {
		return false
	}
	return s.api.resumeTap(ctx, s.id, paused)
}
