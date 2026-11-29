package codexintegration

import (
	"context"
	"encoding/json"
	"github.com/BenjaminBenetti/fleet-man/internal/mcpbridge"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/agentstrategy"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFooterProtocolAndHeartbeat(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "fleet-footer")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "status.json")
	srv := FooterServer(path)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "statusline" {
		t.Fatalf("tools: %+v", list.Tools)
	}
	meta, _ := json.Marshal(list.Tools[0].Meta)
	if !strings.Contains(string(meta), `"type":"statusline"`) || !strings.Contains(string(meta), footerURI) {
		t.Fatal(string(meta))
	}
	read := func() string {
		t.Helper()
		res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: footerURI})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" {
			t.Fatal(res)
		}
		return res.Contents[0].Text
	}
	if got := read(); got != "null" {
		t.Fatal(got)
	}
	status := agentstrategy.StatusModFile{Fleet: "one", Instance: "dev", UpdatedAt: 1000, Live: true, Working: 2, Idle: 1}
	write := func() {
		b, _ := json.Marshal(status)
		if err := os.WriteFile(path, b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if got := read(); got != `"one/dev"` {
		t.Fatal(got)
	}
	status.UpdatedAt = 5000
	status.Stops = []agentstrategy.StatusModStop{{Fleet: "two", Instance: "test", At: 4000}}
	write()
	if got := read(); !strings.Contains(got, "2 working") || !strings.Contains(got, "1 idle") || !strings.Contains(got, "two/test stopped") {
		t.Fatal(got)
	}
	status.Live = false
	write()
	if got := read(); got != `"one/dev"` {
		t.Fatal(got)
	}

	socket, err := net.Listen("unix", filepath.Join(filepath.Dir(path), mcpbridge.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	if got := read(); !strings.Contains(got, "Fleet MCP available") {
		t.Fatal(got)
	}

	var v footerView
	now := time.Now()
	status.Live = true
	b, _ := json.Marshal(status)
	v.render(b, now)
	status.UpdatedAt++
	b, _ = json.Marshal(status)
	v.render(b, now)
	if got := v.render(b, now.Add(time.Minute)); got == nil || *got != "one/dev" {
		t.Fatal("stale heartbeat showed counts")
	}
}
