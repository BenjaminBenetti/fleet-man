package desktop

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestGNOMEPointerPrivateBus(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(run, "fleet-gnome-bus")
	// A missing marker must never trigger automatic bus discovery, even
	// when a caller has supplied a valid-looking session address.
	address := "unix:path=/tmp/dbus-abcdefghij,guid=" + testDesktopID()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	if _, err := newGNOMEPointer(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "new desktop session") {
		t.Fatalf("missing marker: %v", err)
	}
	if !gnomeBusAddress.MatchString(address) {
		t.Fatal("rejected dbus-run-session address")
	}
	for _, bad := range []string{
		"tcp:host=localhost,port=1", "unix:path=/run/dbus/system_bus_socket",
		"unix:path=/tmp/dbus-foo/../../bar", address + ";autolaunch:", address + "\n",
	} {
		if err := os.WriteFile(marker, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newGNOMEPointer(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "invalid GNOME") {
			t.Errorf("unexpected result for %q: %v", bad, err)
		}
	}

	// A server that accepts the connection but never answers the auth
	// request should still honor cancellation.
	name := "/tmp/dbus-" + testDesktopID()
	listener, err := net.Listen("unix", "@"+name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.WriteFile(marker, []byte("unix:abstract="+name), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := newGNOMEPointer(ctx, dir); err == nil || ctx.Err() == nil {
		t.Fatalf("stalled bus: %v (context %v)", err, ctx.Err())
	}
}

type mutterCall struct {
	method string
	args   []any
}

type recordingMutterSession struct {
	dbus.BusObject
	calls []mutterCall
}

func (s *recordingMutterSession) CallWithContext(_ context.Context, method string, _ dbus.Flags, args ...any) *dbus.Call {
	s.calls = append(s.calls, mutterCall{strings.TrimPrefix(method, mutterRemote+".Session."), args})
	return &dbus.Call{}
}

func TestGNOMEPointerEvents(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	conn, err := dbus.NewConn(client)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	session := new(recordingMutterSession)
	p := gnomePointer{conn, session}
	if err := p.Move(-17, 32767); err != nil {
		t.Fatal(err)
	}
	for button := byte(1); button <= 9; button++ {
		for _, down := range []bool{true, false} {
			if err := p.Button(button, down); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := p.Close(); err != nil || conn.Connected() {
		t.Fatalf("stopping remote input: %v, still connected: %v", err, conn.Connected())
	}
	want := []mutterCall{{"NotifyPointerMotionRelative", []any{float64(-17), float64(32767)}}}
	click := func(code int32) {
		want = append(want, mutterCall{"NotifyPointerButton", []any{code, true}}, mutterCall{"NotifyPointerButton", []any{code, false}})
	}
	click(0x110)
	click(0x112)
	click(0x111)
	for _, axis := range []uint32{0, 1} {
		for _, step := range []int32{-1, 1} {
			want = append(want, mutterCall{"NotifyPointerAxisDiscrete", []any{axis, step}})
		}
	}
	click(0x113)
	click(0x114)
	want = append(want, mutterCall{"Stop", nil})
	if !reflect.DeepEqual(session.calls, want) {
		t.Errorf("Mutter input calls = %#v, want %#v", session.calls, want)
	}
}
