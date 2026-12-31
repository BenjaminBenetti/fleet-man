package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAppViewStdio(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(4 * time.Second)
	_ = ln.SetDeadline(deadline)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	// Reply only after EOF so a missing half-close is observable.
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(deadline)
		b, err := io.ReadAll(conn)
		if err == nil {
			_, _ = conn.Write(b)
		}
	}()
	for _, p := range []string{"0", "65536", "192.0.2.1:80", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)} {
		cmd := newAppViewCmd()
		cmd.SetArgs([]string{"stdio", p})
		const data = "request\x00\r\n"
		cmd.SetIn(strings.NewReader(data))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.ExecuteContext(ctx)
		if p == strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) {
			if err != nil || out.String() != data {
				t.Fatalf("forwarded %q: %v", out.String(), err)
			}
		} else if err == nil {
			t.Fatalf("accepted %q", p)
		}
	}
}
