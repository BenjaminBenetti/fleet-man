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
	name := tapPrefix + "receive-" + strings.Repeat("a", 24)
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
			if err := enc.Encode(creation{path, name, token}); err != nil {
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
