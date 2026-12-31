package appview

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGuardCreation(t *testing.T) {
	const token = "00112233445566778899aabb"
	name := tapPrefix + "tap-" + token
	id := strings.Repeat("b", 64)
	for _, test := range []struct {
		name, label, status string
		disarm, remove      bool
	}{
		{"died during upload", token, "created", false, true},
		{"started", token, "running", false, false},
		{"another fleet", "other", "created", false, false},
		{"disarmed", token, "created", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var removed, inspected atomic.Bool
			path := testDockerSocket(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.URL.Path == "/_ping":
					if test.disarm {
						t.Error("guard contacted Docker after disarm")
					}
				case req.Method == "GET" && req.URL.Path == "/containers/"+name+"/json":
					if !inspected.Swap(true) {
						http.NotFound(w, req) // create still in flight
						return
					}
					fmt.Fprintf(w, `{"ID":%q,"Name":%q,"Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Status":%q}}`,
						id, "/"+name, tapLabel, test.label, test.status)
				case req.Method == "DELETE" && req.RequestURI == "/containers/"+id:
					removed.Store(true)
				default:
					t.Errorf("unsafe request %s %s", req.Method, req.RequestURI)
				}
			})
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			enc := json.NewEncoder(w)
			if err := enc.Encode(creation{Socket: path, Name: name, Token: token}); err != nil {
				t.Fatal(err)
			}
			if test.disarm {
				if err := enc.Encode(true); err != nil {
					t.Fatal(err)
				}
			}
			w.Close()
			if err := GuardCreation(t.Context(), r); err != nil || removed.Load() != test.remove {
				t.Fatalf("removed=%t err=%v", removed.Load(), err)
			}
		})
	}
}

func TestCreateTapMissingReply(t *testing.T) {
	const token = "00112233445566778899aabb"
	name := tapPrefix + "receive-" + strings.Repeat("a", 24)
	id := strings.Repeat("b", 64)
	for _, mode := range []string{"lost", "truncated", "conflict", "replaced", "started"} {
		t.Run(mode, func(t *testing.T) {
			var removed, seen atomic.Bool
			path := testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/containers/create":
					if mode == "conflict" {
						w.WriteHeader(http.StatusConflict)
						return
					}
					if mode == "lost" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						conn.Close()
						return
					}
					fmt.Fprint(w, `{"Id":"`)
				case "/_ping":
					if mode == "conflict" {
						t.Error("attempted cleanup of a conflicting reservation")
					}
				case "/containers/" + name + "/json":
					if !seen.Swap(true) {
						http.NotFound(w, r) // create still in flight
						return
					}
					label, state := token, "created"
					if mode == "replaced" {
						label = "other"
					}
					if mode == "started" {
						state = "running"
					}
					fmt.Fprintf(w, `{"ID":%q,"Name":%q,"Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Status":%q}}`,
						id, "/"+name, tapLabel, label, state)
				case "/containers/" + id:
					if r.Method != "DELETE" || r.URL.RawQuery != "" {
						t.Error("expected removal without force")
					}
					removed.Store(true)
				default:
					t.Error(r.RequestURI)
				}
			})
			d := newDockerAPI(path)
			defer d.client.CloseIdleConnections()
			got, err := d.createTap(t.Context(), name, token, []byte("{}"))
			if err == nil || got != "" || removed.Load() != (mode == "lost" || mode == "truncated") {
				t.Fatalf("id=%q err=%v removed=%t", got, err, removed.Load())
			}
		})
	}
}

func TestIndependentReceiverGuard(t *testing.T) {
	id, app := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, action := range []string{"kill", "reload", "unrelated", "replaced"} {
		t.Run(action, func(t *testing.T) {
			var calls atomic.Int32
			c := creation{Token: strings.Repeat("9", 24), Network: strings.Repeat("c", 64)}
			c.Name = tapPrefix + "receive-" + strings.Repeat("a", 24)
			if !c.valid() {
				t.Fatal("rejected a valid receiver")
			}
			c.Socket = testDockerSocket(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/_ping":
				case "/events":
					sig := "15"
					if action == "reload" {
						sig = "1"
					}
					fmt.Fprintf(w, `{"ID":%q,"Type":"container","Action":"kill","Actor":{"Attributes":{"signal":%q}}}`, app, sig)
				case "/networks/" + c.Network:
					member := app
					if action == "unrelated" {
						member = "other"
					}
					fmt.Fprintf(w, `{"Containers":{%q:{}}}`, member)
				case "/containers/" + c.Name + "/json":
					owner := c.Token
					if action == "replaced" {
						owner = "other"
					}
					fmt.Fprintf(w, `{"ID":%q,"Name":%q,"Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true}}`,
						id, "/"+c.Name, tapLabel, owner)
				case "/networks/" + c.Network + "/disconnect":
					var body struct {
						Container string
						Force     bool
					}
					if req.Method != "POST" || json.NewDecoder(req.Body).Decode(&body) != nil || body.Container != id || body.Force {
						t.Error("unsafe disconnect")
					}
					calls.Add(1)
				default:
					t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
				}
			})
			c.shutdown(t.Context())
			want := int32(0)
			if action == "kill" {
				want = 1
			}
			if calls.Load() != want {
				t.Fatalf("disconnects=%d want %d", calls.Load(), want)
			}
		})
	}
}

func TestReceiverGuardRemovesFrozenOrphan(t *testing.T) {
	id := strings.Repeat("b", 64)
	c := creation{Network: strings.Repeat("a", 64), Token: strings.Repeat("9", 24), Name: tapPrefix + "receive-" + strings.Repeat("a", 24)}
	var removed atomic.Bool
	c.Socket = testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
		case "/containers/" + c.Name + "/json", "/containers/" + id + "/json":
			fmt.Fprintf(w, `{"ID":%q,"Name":%q,"Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Status":"paused"}}`, id, "/"+c.Name, tapLabel, c.Token)
		case "/containers/" + id:
			if r.Method != "DELETE" || r.URL.Query().Get("force") != "1" {
				t.Error("expected forced removal")
			}
			removed.Store(true)
		default:
			t.Error(r.URL.Path)
		}
	})
	if err := c.cleanup(t.Context()); err != nil || !removed.Load() {
		t.Fatal("paused relay retained the network", err)
	}
}

func TestGuardWakesOnlyItsOwnReceiver(t *testing.T) {
	id := strings.Repeat("b", 64)
	c := creation{Network: strings.Repeat("a", 64), Token: strings.Repeat("9", 24), Name: tapPrefix + "receive-" + strings.Repeat("a", 24)}
	for _, mode := range []string{"pause", "stop", "changed name", "other observer", "terminating", "already resumed"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			c.Socket = testDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ping":
				case "/events":
					token, action, sig := c.Token, "pause", ""
					switch mode {
					case "other observer":
						token = "other"
					case "stop":
						action, sig = "kill", "19"
					case "terminating":
						action, sig = "kill", "9"
					}
					for range 2 {
						fmt.Fprintf(w, `{"ID":%q,"Type":"container","Action":%q,"Actor":{"Attributes":{%q:%q,"signal":%q}}}`+"\n", id, action, tapLabel, token, sig)
					}
				case "/containers/" + id + "/json":
					name := c.Name
					if mode == "changed name" {
						name = "other"
					}
					fmt.Fprintf(w, `{"ID":%q,"Name":%q,"Config":{"Labels":{%q:%q}},"HostConfig":{"AutoRemove":true},"State":{"Status":"running","Paused":%t}}`,
						id, "/"+name, tapLabel, c.Token, mode == "pause" || mode == "changed name")
				default:
					want := "/containers/" + id + "/unpause"
					if mode == "stop" {
						want = "/containers/" + id + "/kill?signal=CONT"
					}
					if r.Method != "POST" || r.RequestURI != want {
						t.Error("unexpected request", r.Method, r.RequestURI)
					}
					requests.Add(1)
				}
			})
			c.shutdown(t.Context())
			want := int32(0)
			if mode == "pause" || mode == "stop" {
				want = 1
			}
			if requests.Load() != want {
				t.Fatalf("sent %d resume requests, want %d", requests.Load(), want)
			}
		})
	}
}
