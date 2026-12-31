package tap

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Some gRPC resolvers keep an address for at least 30 seconds, even
// after GOAWAY. Only help clients that still dial the old address.
const DrainLimit = 45 * time.Second

var errAliasLost = errors.New("collector no longer owns the alias")

// A relay that replaces a failed one receives the same fixed addresses
// and deadline. It cannot claim a name or send its own acknowledgements.
type Drain struct {
	Alias         string
	Resolver      netip.Addr `json:",omitzero"`
	Local, Target []netip.Addr
	Until         time.Time
}

type relayListeners map[netip.AddrPort]*net.TCPListener

func (l relayListeners) close() {
	for _, ln := range l {
		ln.Close()
	}
}

func matchesAlias(ctx context.Context, alias string, resolver netip.Addr, expected []netip.Addr) bool {
	check, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	ips, err := resolveAlias(check, alias, resolver)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !slices.Contains(expected, ip.Unmap()) {
			return false
		}
	}
	return true
}

func (r *Drain) serve(parent context.Context, scope Scope, prepared relayListeners) error {
	if len(r.Local) == 0 || len(r.Target) == 0 || r.Alias == "" || !r.Until.After(time.Now()) {
		return errors.New("invalid handover")
	}
	for _, ip := range r.Local {
		if !ip.IsGlobalUnicast() {
			return errors.New("invalid handover address")
		}
	}
	for _, ip := range r.Target {
		if !ip.IsGlobalUnicast() || slices.Contains(r.Local, ip) {
			return errors.New("invalid handover destination")
		}
	}
	ctx, cancel := context.WithTimeout(parent, min(time.Until(r.Until), DrainLimit))
	defer cancel()
	owner := &aliasOwner{check: func() bool { return matchesAlias(ctx, r.Alias, r.Resolver, r.Target) }, retire: make(chan struct{})}
	if !owner.confirm() {
		return errAliasLost
	}
	return r.relay(ctx, scope, owner, prepared)
}

// The receiver has already closed. Bind the exact addresses it used to
// own. Never accept a host, port or destination from the TCP stream.
func (r *Drain) relay(parent context.Context, scope Scope, owner *aliasOwner, prepared relayListeners) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()

	type client struct {
		peer *net.TCPConn
		dst  netip.AddrPort
	}
	incoming := make(chan client)
	for _, ip := range r.Local {
		for _, port := range scope.Ports {
			dest := r.Target[0]
			for _, candidate := range r.Target {
				if candidate.Is4() == ip.Is4() {
					dest = candidate
				}
			}
			local := netip.AddrPortFrom(ip, port)
			ln := prepared[local]
			if ln == nil {
				var err error
				ln, err = net.ListenTCP("tcp", net.TCPAddrFromAddrPort(local))
				if err != nil {
					return err
				}
			} else {
				delete(prepared, local)
			}
			defer ln.Close()
			wg.Go(func() {
				defer cancel()
				for {
					peer, err := ln.AcceptTCP()
					if err != nil {
						return
					}
					ip := peer.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
					if scope.Sender(ip, port) == "" {
						peer.Close()
						continue
					}
					select {
					case incoming <- client{peer, netip.AddrPortFrom(dest, port)}:
					case <-ctx.Done():
						peer.Close()
						return
					}
				}
			})
		}
	}
	const maxClients = 256
	finished := make(chan bool, maxClients)
	active, used := 0, false
	check := time.NewTicker(250 * time.Millisecond)
	defer check.Stop()
	// A cached client may wait out its 10s SDK timeout before redialing.
	// Refused dials during collector startup do not count as a drain.
	first := time.After(15 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-owner.retire:
			return errAliasLost
		case <-check.C:
			if !owner.confirm() {
				return errAliasLost
			}
		case <-first:
			if active == 0 {
				return nil
			}
			first = nil
		case c := <-incoming:
			if active >= maxClients {
				c.peer.Close()
				continue
			}
			active++
			wg.Go(func() {
				defer c.peer.Close()
				finished <- owner.confirm() && forward(ctx, c.peer, c.dst)
			})
		case connected := <-finished:
			active--
			used = used || connected
			if active == 0 && (used || first == nil) {
				return nil
			}
		}
	}
}

// No OTLP parsing, retries or synthetic acknowledgements. Preserve
// half-closes so a client that finishes writing can still read the reply.
func forward(ctx context.Context, peer *net.TCPConn, dst netip.AddrPort) bool {
	dialer := net.Dialer{Timeout: 250 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", dst.String())
	if err != nil {
		_ = peer.SetLinger(0)
		return false
	}
	upstream := conn.(*net.TCPConn)
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() {
		peer.Close()
		upstream.Close()
	})
	defer stop()
	copyStream := func(dst, src *net.TCPConn) {
		if _, err := io.Copy(dst, src); err != nil {
			dst.Close()
			return
		}
		_ = dst.CloseWrite()
	}
	done := make(chan struct{})
	go func() {
		copyStream(upstream, peer)
		close(done)
	}()
	copyStream(peer, upstream)
	<-done
	return true
}
