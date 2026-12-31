package tap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestDrainRejectsUntrustedRoutes(t *testing.T) {
	local := netip.MustParseAddr("10.12.0.5")
	for _, target := range []string{"10.12.0.5", "0.0.0.0", "127.0.0.1", "::1", "fe80::1", "224.0.0.1"} {
		r := Drain{Alias: "receiver", Local: []netip.Addr{local}, Target: []netip.Addr{netip.MustParseAddr(target)}, Until: time.Now().Add(DrainLimit)}
		if err := r.serve(t.Context(), Scope{}, nil); err == nil {
			t.Fatalf("accepted %s", target)
		}
	}
}

// Two loopback addresses let the old and new endpoints listen on exactly
// the same port, without changing DNS or using a non-local interface.
func TestRelay(t *testing.T) {
	for _, action := range []string{"finish", "queued", "cancel", "alias changed", "refused", "unrelated"} {
		t.Run(action, func(t *testing.T) {
			old, dst := netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1")
			test, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(old, 0)))
			if err != nil {
				t.Skip("second loopback address unavailable")
			}
			test.Close()
			server, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(dst, 0)))
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			port := server.Addr().(*net.TCPAddr).AddrPort().Port()
			end := time.Now().Add(3 * time.Second)
			_ = server.SetDeadline(end)
			if action == "refused" {
				server.Close()
			}
			scope := Scope{Sources: map[netip.Addr]string{dst: "api"}, Ports: []uint16{port}}
			if action == "unrelated" {
				delete(scope.Sources, dst)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var changed atomic.Bool
			owner := &aliasOwner{check: func() bool { return !changed.Load() }, retire: make(chan struct{})}
			r := Drain{Local: []netip.Addr{old}, Target: []netip.Addr{dst}}
			done := make(chan error, 1)
			prepared := make(relayListeners)
			if action == "queued" {
				if runtime.GOOS != "linux" {
					t.Skip("FREEBIND requires Linux")
				}
				prepared.bind(ctx, r.Local, scope.Ports)
				if len(prepared) != 1 {
					t.Fatal("could not queue a connection during reattachment")
				}
			}
			serve := func() {
				defer prepared.close()
				done <- r.relay(ctx, scope, owner, prepared)
			}
			if action != "queued" {
				go serve()
			}
			open := func() *net.TCPConn {
				t.Helper()
				for {
					peer, err := net.DialTCP("tcp4", &net.TCPAddr{IP: dst.AsSlice()}, net.TCPAddrFromAddrPort(netip.AddrPortFrom(old, port)))
					if err == nil {
						_ = peer.SetDeadline(end)
						return peer
					}
					select {
					case err := <-done:
						t.Fatalf("relay stopped before accepting a connection: %v", err)
					default:
					}
					if time.Now().After(end) {
						t.Fatal(err)
					}
					time.Sleep(time.Millisecond)
				}
			}
			client := open()
			defer client.Close()
			var early []byte
			if action == "queued" {
				// Send the first bytes before the observer approves
				// the endpoint and the helper begins accepting.
				early = []byte("before approval")
				if _, err := client.Write(early); err != nil {
					t.Fatal(err)
				}
				go serve()
			}
			if action == "refused" || action == "unrelated" {
				_, _ = client.Write([]byte("no collector"))
				n, err := client.Read(make([]byte, 32))
				var ne net.Error
				if n != 0 || err == nil || errors.As(err, &ne) && ne.Timeout() {
					t.Fatalf("expected prompt refusal, got %d bytes, %v", n, err)
				}
				if action == "unrelated" {
					_ = server.SetDeadline(time.Now().Add(20 * time.Millisecond))
					if c, err := server.Accept(); err == nil {
						c.Close()
						t.Fatal("relayed an unknown sender")
					}
				}
				cancel()
			} else {
				upstream, err := server.AcceptTCP()
				if err != nil {
					t.Fatal(err)
				}
				defer upstream.Close()
				_ = upstream.SetDeadline(end)
				switch action {
				case "finish", "queued":
					payload := bytes.Repeat([]byte{0, 1, 255, 42}, 20000)
					if _, err := client.Write(payload); err != nil {
						t.Fatal(err)
					}
					if err := client.CloseWrite(); err != nil {
						t.Fatal(err)
					}
					if got, err := io.ReadAll(upstream); err != nil || !bytes.Equal(got, append(early, payload...)) {
						t.Fatalf("request changed, %d bytes, %v", len(got), err)
					}
					reply := []byte("collector response\x00\xff")
					if _, err := upstream.Write(reply); err != nil {
						t.Fatal(err)
					}
					upstream.Close()
					if got, err := io.ReadAll(client); err != nil || !bytes.Equal(reply, got) {
						t.Fatalf("unexpected reply %q, %v", got, err)
					}
				case "cancel":
					cancel()
				case "alias changed":
					changed.Store(true)
				}
			}
			select {
			case err := <-done:
				if action == "alias changed" && !errors.Is(err, errAliasLost) || action != "alias changed" && err != nil {
					t.Fatalf("%s: unexpected relay result %v", action, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("relay still holding the network")
			}
		})
	}
}
