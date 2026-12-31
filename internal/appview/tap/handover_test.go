package tap

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	h2 "golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestWaitForRoute(t *testing.T) {
	for _, mode := range []string{"observer frozen", "slow collector", "lease expired"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				detached := make(chan struct{})
				drain := make(chan *Drain, 1)
				r := receiver{detached: detached, drain: drain}
				ctx, cancel := context.WithTimeout(t.Context(), Lease)
				defer cancel()
				result := make(chan *Drain, 1)
				prepared := false
				go func() { result <- r.waitForRoute(ctx, func() { prepared = true }) }()
				synctest.Wait()
				if prepared {
					t.Fatal("prepared a relay before releasing the name")
				}
				if mode != "observer frozen" {
					close(detached)
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if mode == "observer frozen" {
					if len(result) != 1 || <-result != nil {
						t.Fatal("held the alias waiting for the observer")
					}
					return
				}
				if !prepared || len(result) != 0 {
					t.Fatal("exited during a slow collector start after releasing the name")
				}
				if mode == "lease expired" {
					time.Sleep(Lease)
					synctest.Wait()
					if len(result) != 1 || <-result != nil {
						t.Fatal("ignored lease expiry")
					}
					return
				}
				route := &Drain{Until: time.Now().Add(DrainLimit)}
				drain <- route
				if <-result != route {
					t.Fatal("lost a late approval")
				}
			})
		})
	}
}

func TestReceiverDrainsHTTP2(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted, release := make(chan struct{}), make(chan struct{})
	ctx := t.Context()
	srv := receiverServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receive(w, r, func() bool {
			close(accepted)
			select {
			case <-release:
				return true
			case <-ctx.Done():
				return false
			}
		})
	}))
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()
	c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(c, h2.ClientPreface); err != nil {
		t.Fatal(err)
	}
	f := h2.NewFramer(c, c)
	f.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	if err := f.WriteSettings(); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	h := hpack.NewEncoder(&b)
	for _, kv := range [][2]string{
		{":method", "POST"}, {":scheme", "http"}, {":authority", "collector"},
		{":path", "/opentelemetry.proto.collector.trace.v1.TraceService/Export"}, {"content-type", "application/grpc"},
	} {
		if err := h.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.WriteHeaders(h2.HeadersFrameParam{StreamID: 1, BlockFragment: b.Bytes(), EndHeaders: true, EndStream: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("export did not start")
	}
	shutdown := make(chan struct{})
	go func() { shutdownReceiver(ctx, srv); close(shutdown) }()
	var goAway, body, ok bool
	for !goAway || !body || !ok {
		frame, err := f.ReadFrame()
		if err != nil {
			t.Fatalf("shutdown before GOAWAY or acknowledgement (%t %t %t): %v", goAway, body, ok, err)
		}
		switch v := frame.(type) {
		case *h2.GoAwayFrame:
			if v.ErrCode != h2.ErrCodeNo || v.LastStreamID != 1 {
				t.Fatalf("GOAWAY %v", v)
			}
			if !goAway {
				close(release)
			}
			goAway = true
		case *h2.DataFrame:
			body = bytes.Equal(v.Data(), make([]byte, 5))
		case *h2.MetaHeadersFrame:
			for _, p := range v.Fields {
				if p.Name == "grpc-status" && p.Value == "0" && v.StreamEnded() {
					ok = true
				}
			}
		}
	}
	c.Close()
	<-shutdown
}
