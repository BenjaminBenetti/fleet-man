package server

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/control"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// Only the launcher is a stand-in. Its stdout is the plain exec fallback.
// Its input goes to the real foreground helper running on the test socket.
func TestLocalApplication(t *testing.T) {
	home, err := os.MkdirTemp("", "app-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	t.Setenv("FLEET_SSH_AGENT_SOCK", "off")
	dir := state.ControlDir("f", "i")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "devcontainer"), `#!/bin/sh
case " $* " in
  *" --container-id recorded "*) ;;
  *) exit 2 ;;
esac
case " $* " in
  *" attach `+control.ContainerMountDir+` "*)
    [ ! -e "$HOME/old" ] || exit 1
    for name do :; done
    /bin/cat > "$HOME/key"
    echo "$name" > "$HOME/name"
    exec /bin/sleep 30 ;;
  *) echo fallback ;;
esac
`)
	inst := &fleet.Instance{Name: "i", Backend: fleet.BackendDevcontainer, WorkspaceDir: home, ContainerID: "recorded"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	launch := applicationLaunch{fleet: "f"}
	fallback := func() {
		t.Helper()
		c, err := openApplication(ctx, inst, launch)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if data, err := io.ReadAll(c); err != nil || strings.TrimSpace(string(data)) != "fallback" {
			t.Fatalf("plain exec: %s, %v", data, err)
		}
	}
	fallback() // control directory exists but is not mounted
	write(control.MountMarkerPath(dir), "")
	write(filepath.Join(home, "old"), "")
	fallback() // earlier helper without attach
	if err := os.Remove(filepath.Join(home, "old")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			name, _ := os.ReadFile(filepath.Join(home, "name"))
			if len(name) == 0 {
				time.Sleep(time.Millisecond)
				continue
			}
			socket := strings.TrimSpace(string(name))
			// A different instance of the helper cannot claim this exec.
			var bad appview.AttachKey
			if err := appview.RunAttached(ctx, dir, socket, bytes.NewReader(bad[:])); err == nil {
				done <- io.ErrUnexpectedEOF
				return
			}
			key, err := os.ReadFile(filepath.Join(home, "key"))
			if err == nil {
				err = appview.RunAttached(ctx, dir, socket, bytes.NewReader(key))
			}
			done <- err
			return
		}
		done <- ctx.Err()
	}()
	c, err := openApplication(ctx, inst, launch)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var hello appview.Event
	if err := appview.NewReader(c).Read(&hello); err != nil || hello.Ready != appview.Protocol {
		t.Fatalf("missing hello: %v, %v", hello, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("socket not retired after handoff: %v, %v", files, err)
	}
	c.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("helper survived EOF")
	}
}
