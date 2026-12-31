package appview

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

func TestTapIsolation(t *testing.T) {
	host := tapSpec{mode: "host"}
	alias := tapSpec{mode: "network", alias: "otel"}
	if alias.name("a") != alias.name("b") || host.name("a") == host.name("b") {
		t.Fatal("stand-ins must share a reservation, capture taps must not")
	}
	for _, tc := range []struct {
		spec  tapSpec
		remap bool
	}{{host, true}, {alias, false}} {
		conf := tc.spec.config("token", tc.remap)
		hc := conf["HostConfig"].(map[string]any)
		if conf["Image"] != "" || hc["AutoRemove"] != true || hc["LogConfig"].(map[string]string)["Type"] != "none" ||
			hc["CapDrop"].([]string)[0] != "ALL" || (hc["UsernsMode"] == "host") != tc.remap || hc["PortBindings"] != nil || hc["Binds"] != nil {
			t.Fatal(conf)
		}
		if tc.spec.alias == "" {
			if hc["CapAdd"].([]string)[0] != "NET_RAW" || conf["NetworkingConfig"] != nil {
				t.Fatal(conf)
			}
		} else if hc["CapAdd"] != nil || conf["NetworkingConfig"] != nil {
			t.Fatal(conf)
		}
	}
}

func TestAliasProbeBeforeClaim(t *testing.T) {
	for _, missing := range []bool{false, true} {
		client, server := net.Pipe()
		_ = server.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan error, 1)
		var claimed atomic.Bool
		path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/networks/net/disconnect" {
				t.Error(r.URL.Path)
			}
			claimed.Store(true)
			w.WriteHeader(http.StatusConflict)
		})
		session := tapSession{tapSpec: tapSpec{alias: "otel", mode: "net"}, api: newDockerAPI(path), id: "receiver"}
		defer session.api.client.CloseIdleConnections()
		go func() {
			defer client.Close()
			done <- session.stream(t.Context(), client, nil)
		}()
		var cmd tap.Control
		if err := json.NewDecoder(server).Decode(&cmd); err != nil || cmd.Probe != "otel" || cmd.Scope != nil || cmd.Alias != "" {
			t.Fatal(cmd, err)
		}
		var payload bytes.Buffer
		if err := tap.Write(&payload, &tap.Record{Ready: missing}); err != nil {
			t.Fatal(err)
		}
		header := [8]byte{1}
		binary.BigEndian.PutUint32(header[4:], uint32(payload.Len()))
		if _, err := server.Write(append(header[:], payload.Bytes()...)); err != nil {
			t.Fatal(err)
		}
		server.Close()
		err := <-done
		if claimed.Load() != missing || !missing && !errors.Is(err, errDNS) || missing && !errors.Is(err, errReserved) {
			t.Fatalf("missing=%t claimed=%t err=%v", missing, claimed.Load(), err)
		}
	}
}

func TestTapCleanupRequiresOwnership(t *testing.T) {
	path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("tried to delete another fleet's helper")
		}
		_, _ = io.WriteString(w, `{"Id":"abc","Config":{"Labels":{"io.fleet.application.tap":"other"}}}`)
	})
	d := newDockerAPI(path)
	defer d.client.CloseIdleConnections()
	d.removeTap("abc", "ours")
}

func TestReleaseReceiver(t *testing.T) {
	for _, paused := range []bool{true, false} {
		var released atomic.Bool
		path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/containers/receiver/json":
				fmt.Fprintf(w, `{"ID":"receiver","State":{"Paused":%t}}`, paused)
			case "/networks/shop/disconnect":
				var request struct{ Container string }
				if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil || request.Container != "receiver" {
					t.Error("wrong disconnect")
				}
				released.Store(true)
			default:
				t.Error("unexpected request", r.URL.Path)
			}
		})
		d := newDockerAPI(path)
		d.releaseReceiver("shop", "receiver")
		defer d.client.CloseIdleConnections()
		if released.Load() == paused {
			t.Fatalf("early disconnect when paused=%t: %t", paused, released.Load())
		}
		released.Store(false)
		d.libpod = &dockerAPI{}
		d.releaseReceiver("shop", "receiver")
		if released.Load() {
			t.Error("raced Podman container cleanup with network disconnect")
		}
	}
}

func TestDockerTapStream(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	scope := tap.Scope{Sources: map[netip.Addr]string{netip.MustParseAddr("10.0.0.2"): "api"}, Ports: []uint16{4317}}
	body := bytes.Repeat([]byte{42}, 123456)
	got := make(chan tap.Record, 1)
	done := make(chan error, 1)
	go func() {
		done <- (&tapSession{tapSpec: tapSpec{scope: scope}}).stream(ctx, client, func(r tap.Record) { got <- r })
	}()
	decoder := json.NewDecoder(server)
	var open tap.Control
	if err := decoder.Decode(&open); err != nil || open.Scope == nil || !scope.Equal(*open.Scope) {
		t.Fatal(open, err)
	}
	var wire bytes.Buffer
	if err := tap.Write(&wire, &tap.Record{Node: "api", Body: body}); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for wire.Len() > 0 {
		p := wire.Next(16384)
		var h [8]byte
		h[0] = 1
		binary.BigEndian.PutUint32(h[4:], uint32(len(p)))
		if _, err := server.Write(append(h[:], p...)); err != nil {
			t.Fatal(err)
		}
		sent += len(p)
		if len(p) == 16384 {
			var cmd tap.Control
			if err := decoder.Decode(&cmd); err != nil || cmd.Ack != uint64(sent) {
				t.Fatal(cmd, err)
			}
		}
	}
	select {
	case r := <-got:
		if !bytes.Equal(r.Body, body) {
			t.Fatal("partial record")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("still attached")
	}
}

func dockerTapRecord(t *testing.T, record tap.Record) []byte {
	t.Helper()
	var wire bytes.Buffer
	if err := tap.Write(&wire, &record); err != nil {
		t.Fatal(err)
	}
	var h [8]byte
	h[0] = 1
	binary.BigEndian.PutUint32(h[4:], uint32(wire.Len()))
	return append(h[:], wire.Bytes()...)
}

type closedTapInput struct {
	*io.PipeReader
	writes int
}

func (p *closedTapInput) Write(b []byte) (int, error) {
	p.writes++
	if p.writes > 1 {
		return 0, io.ErrClosedPipe
	}
	return len(b), nil
}

func TestReceiverReadsLastRecordAfterWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		defer w.Close()
		pipe := &closedTapInput{PipeReader: r}
		changes := make(chan tap.Scope, 1)
		changes <- tap.Scope{}
		s := tapSession{tapSpec: tapSpec{alias: "receiver"}, route: &tap.Drain{}, changes: changes}
		done := make(chan error, 1)
		go func() { done <- s.stream(t.Context(), pipe, nil) }()
		synctest.Wait()
		if pipe.writes != 2 {
			t.Fatal("did not reach the failed command")
		}
		if _, err := w.Write(dockerTapRecord(t, tap.Record{Drained: true})); err != nil {
			t.Fatal("lost the final record", err)
		}
		if err := <-done; err != nil {
			t.Fatal("treated an orderly exit as a killed relay", err)
		}
	})
}

type relayTransport struct{ resumes int }

func (c *relayTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	switch r.Method + " " + r.URL.RequestURI() {
	case "GET /containers/ours/json":
		body = fmt.Sprintf(`{"Id":"ours","Config":{"Labels":{%q:"token"}},"HostConfig":{"AutoRemove":true},"State":{"Running":true},"NetworkSettings":{"Networks":{"shop":{"NetworkID":"net","IPAddress":"10.0.0.3"}}}}`, tapLabel)
	case "POST /containers/ours/kill?signal=CONT":
		c.resumes++
	default:
		return nil, errors.New("unexpected Docker request")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(body))}, nil
}

func TestRelayWatchdogRearmsOnlyAfterRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		docker := new(relayTransport)
		session := tapSession{
			tapSpec: tapSpec{mode: "net", network: "shop", alias: "receiver"},
			api:     &dockerAPI{client: &http.Client{Transport: docker}},
			id:      "ours", token: "token",
			route: &tap.Drain{Local: []netip.Addr{netip.MustParseAddr("10.0.0.3")}, Until: time.Now().Add(tap.DrainLimit)},
		}
		pulse := make(chan struct{}, 1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			session.control(t.Context(), json.NewEncoder(io.Discard), nil, pulse, nil)
		}()
		for i := 1; i <= 2; i++ {
			pulse <- struct{}{}
			synctest.Wait()
			time.Sleep(time.Second)
			synctest.Wait()
			if docker.resumes != i {
				t.Fatalf("after pause %d, got %d wakeups", i, docker.resumes)
			}
		}
		// No further heartbeat. Give up instead of repeatedly waking a hung relay.
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-done:
			if docker.resumes != 2 {
				t.Fatal("retried without evidence of recovery")
			}
		default:
			t.Fatal("hung relay still has a lease")
		}
	})
}

func TestRelayReopensWithoutAlias(t *testing.T) {
	for _, end := range []tap.Record{{Drained: true}, {Alive: true}, {Drained: true, DrainFailed: true}} {
		client, server := net.Pipe()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		_ = server.SetDeadline(time.Now().Add(3 * time.Second))
		route := &tap.Drain{
			Alias:  "receiver",
			Local:  []netip.Addr{netip.MustParseAddr("10.0.0.3")},
			Target: []netip.Addr{netip.MustParseAddr("10.0.0.4")},
			Until:  time.Now().Add(7 * time.Second),
		}
		s := tapSession{tapSpec: tapSpec{alias: route.Alias}, route: route}
		done := make(chan error, 1)
		go func() {
			defer client.Close()
			done <- s.stream(ctx, client, func(tap.Record) { t.Error("relay emitted telemetry") })
		}()
		var open tap.Control
		if err := json.NewDecoder(server).Decode(&open); err != nil || open.Probe != "" ||
			open.Alias != "" || open.Drain == nil || !open.Drain.Until.Equal(route.Until) ||
			open.Drain.Alias != route.Alias || !slices.Equal(open.Drain.Target, route.Target) {
			t.Errorf("unsafe relay restart: %+v (%v)", open, err)
		}
		if _, err := server.Write(dockerTapRecord(t, end)); err != nil {
			t.Error(err)
		}
		server.Close()
		err := <-done
		cancel()
		if (err == nil) != (end.Drained && !end.DrainFailed) || errors.Is(err, errDrain) != end.DrainFailed {
			t.Errorf("drained=%t, failed=%t: %v", end.Drained, end.DrainFailed, err)
		}
	}
}

func TestTapRejectsStderr(t *testing.T) {
	r := dockerStdout{r: bytes.NewReader([]byte{2, 0, 0, 0, 0, 0, 0, 1, 'x'})}
	if data, err := io.ReadAll(&r); err == nil || len(data) != 0 {
		t.Fatal("unexpected stderr")
	}
}
