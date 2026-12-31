package desktop

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestWaylandSelection(t *testing.T) {
	for _, tc := range []struct{ env, socket, manager string }{
		{"hyprland", "wayland-1", "ext_data_control_manager_v1"},
		{"kde", "wayland-0", "zwlr_data_control_manager_v1"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			dir := t.TempDir()
			run := filepath.Join(dir, "run")
			if err := os.Mkdir(run, 0700); err != nil {
				t.Fatal(err)
			}
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(run, tc.socket), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			_ = listener.SetDeadline(time.Now().Add(3 * time.Second))
			result := make(chan [5]bool, 1)
			go func() {
				s := watchWaylandSelection(t.Context(), dir, tc.env)
				defer s.Close()
				result <- [5]bool{s.Changed(), s.Changed(), s.Changed(), s.Changed(), s.Changed()}
			}()
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			// The only requests after setup must be syncs. In particular
			// no offer.receive may request the contents of either selection.
			expect := func(request []byte, callback uint32, events ...[]byte) {
				t.Helper()
				want := append(request, wlRequest(1, 0, wlWords(callback))...)
				got := make([]byte, len(want))
				if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("request %x, want %x, err %v", got, want, err)
				}
				events = append(events, wlRequest(callback, 0, wlWords(0)))
				if _, err := conn.Write(bytes.Join(events, nil)); err != nil {
					t.Fatal(err)
				}
			}
			expect(wlRequest(1, 1, wlWords(2)), 3,
				wlRequest(2, 0, wlWords(17), wlString("wl_seat"), wlWords(9)),
				wlRequest(2, 0, wlWords(38), wlString(tc.manager), wlWords(1)))
			bind := append(wlBind(17, "wl_seat", 4), wlBind(38, tc.manager, 5)...)
			bind = append(bind, wlRequest(5, 1, wlWords(6, 4))...)
			offer := wlRequest(6, 1, wlWords(0xff000001))
			clearSelection := wlRequest(6, 1, wlWords(0))
			expect(bind, 7, offer)                               // initial selection
			expect(nil, 8, wlRequest(6, 3, wlWords(0xff000002))) // primary only
			expect(nil, 9, clearSelection)
			expect(nil, 10)                        // interrupt
			expect(nil, 11, clearSelection, offer) // same bytes, newly offered
			expect(nil, 12, wlRequest(6, 2))       // finished
			if got := <-result; got != [5]bool{false, false, false, true, false} {
				t.Fatalf("selection changes: %v", got)
			}
		})
	}
}

func TestWaylandSelectionUnavailable(t *testing.T) {
	s := watchWaylandSelection(t.Context(), t.TempDir(), "kde")
	if s != nil || s.Changed() {
		t.Fatal("missing compositor should disable selection notifications")
	}
	s.Close()
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer server.Close()
		s := &waylandSelection{conn: client, callback: 7}
		start := time.Now()
		if s.Changed() || time.Since(start) != offerSyncTimeout {
			t.Fatal("unresponsive compositor must time out without signalling a copy")
		}
		s.Close()
	})
}
