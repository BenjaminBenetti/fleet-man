package tap

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Use the engine's DNS on this network, never a search path or a
// resolver in fleetd's own namespace. A positive answer can belong to a
// service outside the visible Docker inventory.
func resolveAlias(ctx context.Context, alias string, dns netip.Addr) ([]netip.Addr, error) {
	if !dns.IsValid() {
		dns = netip.MustParseAddr("127.0.0.11")
	}
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, netip.AddrPortFrom(dns, 53).String())
	}}
	return resolver.LookupNetIP(ctx, "ip", alias+".")
}

func aliasMissing(ctx context.Context, alias string, server netip.Addr) bool {
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := resolveAlias(check, alias, server)
	var dns *net.DNSError
	return len(ips) == 0 && (err == nil || errors.As(err, &dns) && dns.IsNotFound)
}

// With a live connection, a sender can submit another batch after the
// real collector joins but before the next periodic DNS check. Require
// a lookup that began after we finished reading that batch. Concurrent
// exports share a check and cannot drive unbounded queries to Docker.
type aliasOwner struct {
	check   func() bool
	mu      sync.Mutex
	checked time.Time
	lost    bool
	retire  chan struct{}
}

func (o *aliasOwner) confirm() bool {
	arrived := time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.lost && !o.checked.After(arrived) {
		if delay := 5*time.Millisecond - time.Since(o.checked); delay > 0 {
			time.Sleep(delay)
		}
		o.checked = time.Now()
		o.lost = !o.check()
		if o.lost {
			close(o.retire)
		}
	}
	return !o.lost
}

type receiver struct {
	emit     func(Record)
	changes  <-chan Scope
	withdraw <-chan struct{}
	detached <-chan struct{}
	drain    <-chan *Drain
}

func (a receiver) forward(ctx context.Context, route *Drain, scope Scope, prepared relayListeners) error {
	err := route.serve(ctx, scope, prepared)
	// Distinguish an orderly exit from a killed process. A stuck
	// observer cannot prevent the exit.
	a.emit(Record{Drained: true, DrainFailed: err != nil})
	select {
	case <-ctx.Done():
	case <-time.After(ReceiverHeartbeat):
	}
	return err
}

// This process lives on the application's network with a missing Docker
// alias. The passive tap copies the requests as usual. Acknowledgements are
// local to the namespace and never depend on fleetd reading its pipe.
func (a receiver) standIn(ctx context.Context, alias string, server netip.Addr, scope Scope) error {
	var own []netip.Addr
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if ip, err := netip.ParsePrefix(a.String()); err == nil && ip.Addr().IsGlobalUnicast() {
			own = append(own, ip.Addr().Unmap())
		}
	}
	ownsName := func() bool { return matchesAlias(ctx, alias, server, own) }
	owner := &aliasOwner{check: ownsName, retire: make(chan struct{})}
	if !owner.confirm() {
		return errors.New("alias unavailable")
	}
	var allowed atomic.Pointer[Scope]
	allowed.Store(&scope)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || allowed.Load().Sources[peer.Addr().Unmap()] == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		receive(w, r, owner.confirm)
	})
	srv := receiverServer(h)
	defer srv.Close()
	failed := make(chan struct{}, len(scope.Ports))
	for _, port := range scope.Ports {
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(int(port)))
		if err != nil {
			return errors.New("stand-in port unavailable")
		}
		go func() {
			_ = srv.Serve(ln)
			failed <- struct{}{}
		}()
	}
	a.emit(Record{Ready: true})
	// Independent of Docker events, its parent and fleetd. One container
	// name per (network,alias) prevents a second fleet claiming the alias.
	check := time.NewTicker(40 * time.Millisecond)
	defer check.Stop()
	independent := false
serving:
	for {
		select {
		case <-owner.retire:
			// A live collector can join the bridge without a create
			// event. Start shutdown even if our observer is frozen.
			a.emit(Record{LostAlias: time.Now().UnixMilli()})
			independent = true
			break serving
		case <-a.withdraw:
			owner.mu.Lock()
			owner.lost = true
			owner.mu.Unlock()
			break serving
		case <-ctx.Done():
			return nil
		case <-failed:
			return errors.New("stand-in stopped")
		case next := <-a.changes:
			allowed.Store(&next)
		case <-check.C:
			owner.confirm() // closes retire on failure
		}
	}
	check.Stop()
	// Shutdown sends GOAWAY and lets accepted streams finish while the
	// interface still exists. Bound a slow or idle peer's hold on the name.
	until := time.Now().Add(DrainLimit)
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	shutdownReceiver(ctx, srv)
	if independent {
		// The observer normally answers while the HTTP streams end.
		// If it is absent, release the name now.
		select {
		case <-a.withdraw:
		case <-ctx.Done():
			return nil
		case <-time.After(10 * time.Millisecond):
			return nil
		}
	}
	a.emit(Record{DrainUntil: until.UnixMilli()})
	prepared := make(relayListeners)
	defer prepared.close()
	if route := a.waitForRoute(ctx, func() { prepared.bind(ctx, own, scope.Ports) }); route != nil {
		return a.forward(ctx, route, *allowed.Load(), prepared)
	}
	return nil
}

// The short timeout protects the name if the observer hangs. Once
// Docker has removed the endpoint we can safely wait for a slow start
// under the original lease and deadline, without holding the network.
func (a receiver) waitForRoute(ctx context.Context, prepare func()) *Drain {
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(750 * time.Millisecond):
		return nil
	case <-a.detached:
	}
	prepare()
	select {
	case <-ctx.Done():
		return nil
	case route := <-a.drain:
		return route
	}
}

func receiverServer(h http.Handler) *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{Handler: h, ErrorLog: log.New(io.Discard, "", 0), Protocols: &protocols, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeaders}
}

func shutdownReceiver(ctx context.Context, srv *http.Server) {
	grace, stop := context.WithTimeout(ctx, 80*time.Millisecond)
	_ = srv.Shutdown(grace)
	stop()
	_ = srv.Close()
}

func receive(w http.ResponseWriter, r *http.Request, confirm func() bool) {
	grpc := r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc")
	path := r.URL.Path
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if grpc {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		switch path {
		case "/opentelemetry.proto.collector.trace.v1.TraceService/Export",
			"/opentelemetry.proto.collector.logs.v1.LogsService/Export":
		default:
			w.Header().Set("Grpc-Status", "12") // unimplemented
			return
		}
	} else if !strings.HasSuffix(path, "/traces") && !strings.HasSuffix(path, "/logs") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	limit := int64(MaxBody)
	if grpc {
		limit += 5 // compression flag and message length
	}
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, limit+1))
	if err != nil || n > limit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if !confirm() {
		if grpc {
			w.WriteHeader(http.StatusOK)
			w.Header().Set("Grpc-Status", "14") // unavailable, retry elsewhere
		} else {
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	if grpc {
		// An empty ExportResponse, in a gRPC envelope, with OK trailers.
		_, _ = w.Write([]byte{0, 0, 0, 0, 0})
		w.Header().Set("Grpc-Status", "0")
	} else if strings.Contains(r.Header.Get("Content-Type"), "json") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	} else {
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}
}
