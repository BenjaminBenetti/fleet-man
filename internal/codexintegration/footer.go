package codexintegration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/agentstrategy"
	"github.com/BenjaminBenetti/fleet-man/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const footerURI = "ui://fleet/status"

// FooterServer serves only the local display resource. Fleet management tools
// are served separately through the per-fleet opt-in control socket.
func FooterServer(path string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "fleet-status", Version: "1"}, nil)
	tool := &mcp.Tool{Name: "statusline", Title: "Fleet status", Description: "Show Fleet instance and agent activity.",
		Meta:        mcp.Meta{"openai/ui": map[string]any{"entrypoints": []map[string]string{{"type": "statusline", "resourceUri": footerURI}}}},
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}
	server.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: footerURI}}}, nil
	})
	var view footerView
	var mu sync.Mutex
	server.AddResource(&mcp.Resource{URI: footerURI, Name: "Fleet status", MIMEType: "application/json"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		mu.Lock()
		defer mu.Unlock()
		data, _ := os.ReadFile(path)
		line := view.render(data, time.Now())
		if line != nil {
			socket, err := os.Stat(filepath.Join(filepath.Dir(path), mcpbridge.SocketName))
			if err == nil && socket.Mode()&os.ModeSocket != 0 {
				*line += "  Fleet MCP available"
			}
		}
		body, err := json.Marshal(line)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: footerURI, MIMEType: "application/json", Text: string(body)}}}, nil
	})
	return server
}

type footerView struct {
	lastStamp  int64
	freshAt    time.Time
	firstStamp int64
}

func (v *footerView) render(data []byte, now time.Time) *string {
	var s agentstrategy.StatusModFile
	if json.Unmarshal(data, &s) != nil || s.UpdatedAt <= 0 || s.Fleet == "" || s.Instance == "" {
		*v = footerView{}
		return nil
	}
	if v.lastStamp == 0 {
		v.firstStamp = s.UpdatedAt
	} else if s.UpdatedAt != v.lastStamp {
		v.freshAt = now
	}
	v.lastStamp = s.UpdatedAt
	line := s.Fleet + "/" + s.Instance
	if s.Live && !v.freshAt.IsZero() && now.Sub(v.freshAt) < 15*time.Second {
		line += fmt.Sprintf("  ● %d working  ○ %d idle", s.Working, s.Idle)
		// A terminal footer has room for the latest stop even during a burst.
		for i := len(s.Stops) - 1; i >= 0; i-- {
			stop := s.Stops[i]
			age := time.Duration(s.UpdatedAt-stop.At)*time.Millisecond + now.Sub(v.freshAt)
			if stop.At > v.firstStamp && age >= 0 && age < 15*time.Second {
				line += "  ⚑ " + stop.Fleet + "/" + stop.Instance + " stopped"
				break
			}
		}
	}
	return &line
}
