package appview

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The socket is local, but its listener is a proxy. A missing self on
// this connection cannot establish that the whole inventory belongs to us.
func TestDockerLocalRelay(t *testing.T) {
	if socket := os.Getenv("FLEET_TEST_RELAY"); socket != "" {
		ln, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		fmt.Print("ready")
		server := http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/_ping":
				fmt.Fprint(w, "OK")
			case "/containers/" + strings.Repeat("a", 64) + "/json":
				http.NotFound(w, r)
			case "/containers/json":
				fmt.Fprint(w, "[]")
			default:
				fmt.Fprint(w, "{}")
			}
		})}
		_ = server.Serve(ln)
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	socket := filepath.Join(t.TempDir(), "relay.sock")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDockerLocalRelay$")
	cmd.Env = []string{"FLEET_TEST_RELAY=" + socket}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	var b [5]byte
	if _, err := io.ReadFull(out, b[:]); err != nil || string(b[:]) != "ready" {
		t.Fatalf("relay did not start: %q %v", b, err)
	}
	for _, self := range []string{"", strings.Repeat("a", 64)} {
		u := testDockerWatch(t, Config{Socket: socket, ContainerID: self})()
		if u.Engine != "none" || u.Detail != errDockerScope.Error() {
			t.Fatalf("trusted local relay as %q: %s", u.Engine, u.Detail)
		}
	}
}
