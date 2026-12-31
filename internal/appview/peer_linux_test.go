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
	"syscall"
	"testing"
	"time"
)

// The socket is local, but its listener is a proxy. A missing self on
// this connection cannot establish that the whole inventory belongs to us.
func TestDockerLocalRelay(t *testing.T) {
	if socket := os.Getenv("FLEET_TEST_RELAY"); socket != "" {
		var ln net.Listener
		var err error
		if socket == "inherited" {
			file := os.NewFile(3, "listener")
			ln, err = net.FileListener(file)
			file.Close()
		} else {
			ln, err = net.Listen("unix", socket)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		if service := os.Getenv("FLEET_TEST_SERVICE"); service != "" {
			// systemd keeps the listener open and passes it to a service.
			file, err := ln.(*net.UnixListener).File()
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			child := exec.Command(service, "-test.run=^TestDockerLocalRelay$")
			child.Env = []string{"FLEET_TEST_RELAY=inherited"}
			child.Stdout, child.ExtraFiles = os.Stdout, []*os.File{file}
			child.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
			_ = child.Run()
			return
		}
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
	for _, service := range []string{"", "podman", "relay"} {
		t.Run("activated="+service, func(t *testing.T) {
			testDockerPeer(t, service)
		})
	}
}

func testDockerPeer(t *testing.T, service string) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	socket := filepath.Join(t.TempDir(), "relay.sock")
	program := os.Args[0]
	if service != "" {
		dir := t.TempDir()
		for _, name := range []string{"systemd", service} {
			if err := os.Symlink(program, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		program, service = filepath.Join(dir, "systemd"), filepath.Join(dir, service)
	}
	cmd := exec.CommandContext(ctx, program, "-test.run=^TestDockerLocalRelay$")
	cmd.Env = []string{"FLEET_TEST_RELAY=" + socket}
	if service != "" {
		cmd.Env = append(cmd.Env, "FLEET_TEST_SERVICE="+service)
	}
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
		if filepath.Base(service) == "podman" {
			if u.Engine != "own" {
				t.Errorf("rejected the local Podman service: %q", u.Detail)
			}
		} else if u.Engine != "none" || u.Detail != errDockerScope.Error() {
			t.Fatalf("trusted local relay as %q: %s", u.Engine, u.Detail)
		}
	}
}
