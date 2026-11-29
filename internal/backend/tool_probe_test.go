package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseToolProbeOutput(t *testing.T) {
	tests := []struct {
		name     string
		output   string
		wantTool string
		wantOK   bool
	}{
		{"claude detected", "claude\n", "claude", true},
		{"copilot detected", "copilot\n", "copilot", true},
		{"codex detected", "codex\n", "codex", true},
		{"gemini detected", "gemini\n", "gemini", true},
		{"auggie detected", "auggie\n", "auggie", true},
		{"no agent", "-\n", "", true},
		{"empty output (exec failure)", "", "", false},
		{"whitespace only (exec failure)", "  \n", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool, ok := ParseToolProbeOutput(tt.output)
			if ok != tt.wantOK {
				t.Fatalf("ParseToolProbeOutput(%q) ok = %v, want %v", tt.output, ok, tt.wantOK)
			}
			if tool != tt.wantTool {
				t.Fatalf("ParseToolProbeOutput(%q) tool = %q, want %q", tt.output, tool, tt.wantTool)
			}
		})
	}
}

func TestToolProbeCodexProcessIdentity(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in -o) echo 100 ;; *) printf '%s\\n' \"$FLEET_TEST_PS\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ps, want string }{
		{"12 11 /usr/bin/codex app-server --listen unix://", "-"},
		{"12 11 /usr/bin/codex -c mcp_servers.fleet={command=fleet} --strict-config app-server", "-"},
		{"12 11 /usr/bin/codex -c model=test mcp get fleet", "-"},
		{"12 11 /usr/bin/codex -- app-server", "codex"},
		{"12 11 /opt/codex/bin/codex-code-mode-host\n13 11 /usr/bin/fleet codex-footer", "-"},
		{"12 11 less /workspaces/codex/notes", "-"},
		{"12 100 /usr/bin/codex", "-"},
		{"12 11 /opt/pkg/bin/codex --no-daemon", "codex"},
		{"12 11 node /opt/@openai/codex/bin/codex.js exec hello", "codex"},
		{"12 11 /usr/bin/codex\n13 11 claude", "claude"},
	} {
		cmd := exec.Command("sh", "-c", ToolProbeScript)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FLEET_TEST_PS="+tc.ps)
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != tc.want {
			t.Errorf("processes %q: got %q, want %q (%v)", tc.ps, got, tc.want, err)
		}
	}
}
