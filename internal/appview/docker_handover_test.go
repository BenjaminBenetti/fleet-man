package appview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
)

func TestDrainAuthorization(t *testing.T) {
	network := "shop_default"
	app := socketContainer("a", "api", "10.0.0.2", time.Now())
	collector := socketContainer("c", "receiver", "10.0.0.3", time.Now())
	second := socketContainer("d", "receiver", "10.0.0.4", time.Now())
	id := app.Networks[network].NetworkID
	w := newCaptureWatch(t.Context(), new(sync.WaitGroup))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	j := &captureJob{
		spec:  tapSpec{alias: "receiver", network: network, mode: id, members: map[string]bool{app.ID: true}},
		ready: true, cancel: cancel, handover: handover{withdraw: make(chan struct{}, 1), target: make(chan []netip.Addr, 1)},
	}
	e := engineUpdate{events: true, Containers: []container{app, collector}}
	for _, bad := range []engineUpdate{
		{Containers: e.Containers},
		{events: true, Containers: []container{collector}},
		{events: true, Containers: []container{app, collector, second}},
		{events: true, Containers: e.Containers, reserved: map[networkName]bool{{network, "receiver"}: true}},
		{events: true, Containers: e.Containers, reserved: map[networkName]bool{{network, ""}: true}},
	} {
		if j.canDrain(bad) {
			t.Fatal("unsafe replacement")
		}
	}
	collector.Node.Status = "stopped"
	if j.canDrain(e) {
		t.Fatal("stopped target")
	}
	collector.Node.Status = "starting"
	dst := collector.Networks[network]
	collector.Networks[network] = dockerNetwork{NetworkID: "other", IPAddress: "10.0.0.3"}
	if j.canDrain(e) {
		t.Fatal("different bridge")
	}
	collector.Networks[network] = dockerNetwork{}
	w.jobs["receiver"] = j
	w.reconcile(e)
	if ctx.Err() != nil || len(j.withdraw) != 1 || len(j.target) != 0 {
		t.Fatal("expected withdrawal before address assignment")
	}
	collector.Networks[network] = dst
	collector.Node.Status = "running"
	w.reconcile(e)
	if len(j.target) != 1 || !slices.Equal(<-j.target, []netip.Addr{netip.MustParseAddr("10.0.0.3")}) {
		t.Fatal("failed to pin the visible collector")
	}
	w.reconcile(e)
	if len(j.target) != 0 || !j.ready || ctx.Err() != nil {
		t.Fatal("second handover on relist")
	}
	if j.canDrain(engineUpdate{events: true, Containers: []container{app, second}}) {
		t.Fatal("followed a different collector")
	}
	dst.IPAddress = "10.0.0.5"
	collector.Networks[network] = dst
	if j.canDrain(e) {
		t.Fatal("followed a changed address")
	}
	w.guard.event(t.Context(), nil, dockerEvent{Action: "kill", ID: collector.ID})
	if ctx.Err() == nil {
		t.Fatal("ignored termination during drain")
	}
}

func TestHandoverNotice(t *testing.T) {
	app := socketContainer("a", "api", "10.0.0.2", time.Now())
	app.Exporter.endpoints = []endpoint{{host: "receiver", port: 4317, alias: true}}
	engine := engineUpdate{Engine: "own", api: &dockerAPI{}, Containers: []container{app}, events: true}
	spec := tapSpec{network: "shop_default", mode: app.Networks["shop_default"].NetworkID, alias: "receiver"}
	for _, action := range []string{"healthy", "interrupted", "off", "never ready", "expired", "another network"} {
		w := newCaptureWatch(t.Context(), new(sync.WaitGroup))
		w.api = engine.api
		w.plan.specs = map[string]tapSpec{}
		job := &captureJob{spec: spec, ready: action != "never ready", cancel: func() {}, until: time.Now().Add(tap.DrainLimit)}
		w.jobs["receiver"] = job
		if action == "expired" {
			job.until = time.Now().Add(-time.Second)
		}
		if action == "another network" {
			job.spec.mode = "other"
		}
		if action == "off" {
			w.update(false, engine)
		} else {
			update := captureProgress{job: job, key: "receiver"}
			if action != "healthy" {
				update.err = errDrain
			}
			w.changed(update, engine)
		}
		v := NewView(&fleetgrpc.AppSources{})
		w.apply(v, engine)
		want := action == "interrupted" || action == "off"
		if (v.Sources.TelemetryDetail == InterruptedHandover) != want {
			t.Errorf("%s: unexpected notice %v", action, v.Sources)
		}
	}
}

func TestReceiverRejoin(t *testing.T) {
	for _, mode := range []string{"ok", "reused", "partial reuse", "paused", "replaced", "network changed", "alias retained", "address changed", "approval missing"} {
		t.Run(mode, func(t *testing.T) {
			var disconnected, connected atomic.Bool
			path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/containers/ours/json":
					token, network, v4, aliases := "token", "net", "10.0.0.3", `["receiver"]`
					if mode == "replaced" {
						token = "other"
					}
					if mode == "network changed" {
						network = "different"
					}
					if connected.Load() {
						if mode != "alias retained" {
							aliases = "null"
						}
						if mode == "address changed" {
							v4 = "10.0.0.99"
						}
					}
					fmt.Fprintf(w, `{"Id":"ours","Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Running":true,"Paused":%t},"NetworkSettings":{"Networks":{"shop":{"NetworkID":%q,"IPAddress":%q,"GlobalIPv6Address":"fd00::3","Aliases":%s}}}}`, tapLabel, token, mode == "paused", network, v4, aliases)
				case "/networks/net/disconnect", "/networks/net/connect":
					var b struct {
						Container      string
						EndpointConfig map[string]map[string]string
					}
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&b) != nil || b.Container != "ours" {
						t.Error("bad network request")
					}
					if r.URL.Path == "/networks/net/disconnect" {
						disconnected.Store(true)
						return
					}
					ip := b.EndpointConfig["IPAMConfig"]
					if !disconnected.Load() || len(b.EndpointConfig) != 1 || ip["IPv4Address"] != "10.0.0.3" || ip["IPv6Address"] != "fd00::3" {
						t.Error("not restoring only the old addresses")
					}
					connected.Store(true)
				default:
					t.Error(r.URL.Path)
				}
			})
			s := tapSession{api: newDockerAPI(path), tapSpec: tapSpec{network: "shop", mode: "net", alias: "receiver"}, id: "ours", token: "token"}
			defer s.api.client.CloseIdleConnections()
			s.local = []netip.Addr{netip.MustParseAddr("10.0.0.3"), netip.MustParseAddr("fd00::3")}
			s.target = make(chan []netip.Addr, 1)
			dst := []netip.Addr{netip.MustParseAddr("10.0.0.4")}
			switch mode {
			case "reused":
				dst = slices.Clone(s.local)
			case "partial reuse":
				dst[0] = netip.MustParseAddr("10.0.0.3")
			case "approval missing":
				dst = nil
			}
			s.target <- dst
			end := time.Now().Add(time.Second)
			joined := s.rejoin(t.Context(), end, func() error {
				if !disconnected.Load() || connected.Load() {
					t.Error("announced release before Docker confirmed removal")
				}
				return nil
			})
			if mode == "ok" {
				if got := s.route; !joined || got == nil || !got.Until.Equal(end) || !slices.Equal(got.Target, dst) || !connected.Load() {
					t.Fatal(got)
				}
			} else if joined {
				t.Fatal("relay should have declined")
			}
			if s.reused != (mode == "reused") {
				t.Fatal("misreported cached address risk")
			}
			if (mode == "reused" || mode == "partial reuse" || mode == "approval missing") && connected.Load() {
				t.Fatal("reclaimed the IP")
			}
			if (mode == "paused" || mode == "replaced" || mode == "network changed") && disconnected.Load() {
				t.Fatal("unsafe detach")
			}
		})
	}
}

func TestWakeOnlyOurRelay(t *testing.T) {
	for _, mode := range []string{"paused", "signal", "another fleet", "wrong IP", "still named", "expired"} {
		t.Run(mode, func(t *testing.T) {
			var woke atomic.Bool
			path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/containers/ours/json" {
					token, aliases := "token", "null"
					if mode == "another fleet" {
						token = "different"
					}
					if mode == "still named" {
						aliases = `["receiver"]`
					}
					fmt.Fprintf(w, `{"Id":"ours","Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Running":true,"Paused":%t},"NetworkSettings":{"Networks":{"shop":{"NetworkID":"net","IPAddress":"10.0.0.3","Aliases":%s}}}}`, tapLabel, token, mode == "paused", aliases)
					return
				}
				want := "/containers/ours/kill?signal=CONT"
				if mode == "paused" {
					want = "/containers/ours/unpause"
				}
				if r.Method != "POST" || r.URL.RequestURI() != want {
					t.Error(r.Method, r.URL.RequestURI())
				}
				woke.Store(true)
			})
			s := tapSession{api: newDockerAPI(path), tapSpec: tapSpec{network: "shop", mode: "net", alias: "receiver"}, id: "ours", token: "token"}
			defer s.api.client.CloseIdleConnections()
			s.route = &tap.Drain{Local: []netip.Addr{netip.MustParseAddr("10.0.0.3")}, Until: time.Now().Add(time.Second)}
			if mode == "expired" {
				s.route.Until = time.Now().Add(-time.Second)
			}
			if mode == "wrong IP" {
				s.route.Local[0] = netip.MustParseAddr("10.0.0.4")
			}
			want := mode == "paused" || mode == "signal"
			if s.wakeReceiver(t.Context()) != want || woke.Load() != want {
				t.Fatal("unsafe recovery")
			}
		})
	}
}
