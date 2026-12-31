package devcontainer

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetlaunch"
)

func TestWithIsolatedTmp(t *testing.T) {
	tests := []struct {
		name string
		env  []string
	}{
		{name: "replaces inherited TMPDIR", env: []string{"PATH=/bin", "TMPDIR=/tmp", "HOME=/root"}},
		{name: "appends when none inherited", env: []string{"PATH=/bin", "HOME=/root"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := withIsolatedTmp(tt.env, "/scratch/x")

			if slices.Contains(got, "TMPDIR=/tmp") {
				t.Fatalf("withIsolatedTmp kept inherited TMPDIR: %#v", got)
			}
			if !slices.Contains(got, "TMPDIR=/scratch/x") {
				t.Fatalf("withIsolatedTmp missing override TMPDIR: %#v", got)
			}
			if !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "HOME=/root") {
				t.Fatalf("withIsolatedTmp dropped unrelated env: %#v", got)
			}

			// Exactly one TMPDIR survives so the override is unambiguous.
			n := 0
			for _, e := range got {
				if strings.HasPrefix(e, "TMPDIR=") {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("withIsolatedTmp produced %d TMPDIR entries, want 1: %#v", n, got)
			}
		})
	}
}

func TestScreenCaptureZeroValue(t *testing.T) {
	// A zero-value ScreenCapture should indicate failure (OK=false).
	var sc backend.ScreenCapture
	if sc.OK {
		t.Fatal("zero-value ScreenCapture should have OK=false")
	}
	if sc.Content != "" {
		t.Fatal("zero-value ScreenCapture should have empty Content")
	}
}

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
		{"empty output", "", "", false},
		{"whitespace only", "  \n", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool, ok := backend.ParseToolProbeOutput(tt.output)
			if ok != tt.wantOK {
				t.Fatalf("ParseToolProbeOutput(%q) ok = %v, want %v", tt.output, ok, tt.wantOK)
			}
			if tool != tt.wantTool {
				t.Fatalf("ParseToolProbeOutput(%q) tool = %q, want %q", tt.output, tool, tt.wantTool)
			}
		})
	}
}

func TestDevcontainerEnvBuildKitMode(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		wantEnv string
		wantErr bool
	}{
		{name: "unset delegates to default"},
		{name: "auto delegates to default", mode: "auto"},
		{name: "never disables buildkit", mode: "never", wantEnv: "DOCKER_BUILDKIT=0"},
		{name: "invalid errors", mode: "sometimes", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FLEET_DEVCONTAINER_BUILDKIT", tt.mode)
			env, err := devcontainerEnv([]string{"PATH=/bin"})
			if tt.wantErr {
				if err == nil {
					t.Fatal("devcontainerEnv() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("devcontainerEnv() error = %v", err)
			}
			if tt.wantEnv != "" && !slices.Contains(env, tt.wantEnv) {
				t.Fatalf("devcontainerEnv() missing %q in %#v", tt.wantEnv, env)
			}
			if tt.wantEnv == "" && slices.Contains(env, "DOCKER_BUILDKIT=0") {
				t.Fatalf("devcontainerEnv() unexpectedly disabled BuildKit: %#v", env)
			}
		})
	}
}

func TestDevcontainerUpArgsUpdateRemoteUserUID(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		want    []string
		wantErr bool
	}{
		{name: "unset delegates to default"},
		{name: "default delegates to default", mode: "default"},
		{name: "never disables uid rewrite", mode: "never", want: []string{"up", "--update-remote-user-uid-default", "never"}},
		{name: "on is passed through", mode: "on", want: []string{"up", "--update-remote-user-uid-default", "on"}},
		{name: "off is passed through", mode: "off", want: []string{"up", "--update-remote-user-uid-default", "off"}},
		{name: "invalid errors", mode: "sometimes", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FLEET_DEVCONTAINER_UPDATE_REMOTE_USER_UID", tt.mode)
			got, err := devcontainerUpArgs([]string{"up"})
			if tt.wantErr {
				if err == nil {
					t.Fatal("devcontainerUpArgs() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("devcontainerUpArgs() error = %v", err)
			}
			if tt.want == nil {
				tt.want = []string{"up"}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("devcontainerUpArgs() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestRunUserCommandsArgs(t *testing.T) {
	t.Run("with agent forwarding off", func(t *testing.T) {
		t.Setenv("SSH_AUTH_SOCK", "")
		t.Setenv(sshAgentSockOverrideEnv, "off")
		got := runUserCommandsArgs("/ws/alpha", "cid123")
		want := []string{"run-user-commands", "--workspace-folder", "/ws/alpha", "--container-id", "cid123"}
		if !slices.Equal(got, want) {
			t.Fatalf("runUserCommandsArgs() = %#v, want %#v", got, want)
		}
	})

	t.Run("with ssh agent threads remote-env", func(t *testing.T) {
		liveAgentSocket(t)
		relayServing(t)
		ws := instanceWorkspace(t)
		got := runUserCommandsArgs(ws, "cid123")
		want := []string{
			"run-user-commands", "--workspace-folder", ws, "--container-id", "cid123",
			"--remote-env", "SSH_AUTH_SOCK=" + wantAgentSock(),
		}
		if !slices.Equal(got, want) {
			t.Fatalf("runUserCommandsArgs() = %#v, want %#v", got, want)
		}
	})
}

func TestForwardStdioCommandArgv(t *testing.T) {
	b := New()
	b.userCache["cid123"] = "node"
	cmd, ok := b.ForwardStdioCommand("cid123", 8080)
	if !ok {
		t.Fatalf("devcontainer backend should support a stdio bridge")
	}
	want := []string{"docker", "exec", "-i", "-u", "node", "cid123", "sh", "-c"}
	if len(cmd.Args) != len(want)+3 || !slices.Equal(cmd.Args[:len(want)], want) {
		t.Fatalf("argv = %v", cmd.Args)
	}
	dir := t.TempDir()
	system := filepath.Join(dir, "system")
	script := strings.ReplaceAll(cmd.Args[len(want)], fleetlaunch.RemotePath, system)
	for _, tc := range []struct{ bin, want string }{
		{".fleet/bin/fleet", "appview stdio 8080"},
		{"system", "appview stdio 8080"},
		{"socat", "STDIO TCP:localhost:8080"},
	} {
		bin := filepath.Join(dir, tc.bin)
		if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$0\" \"$@\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		sh := exec.Command("sh", "-c", script, cmd.Args[len(want)+1], cmd.Args[len(want)+2])
		sh.Env = []string{"HOME=" + dir, "PATH=" + dir}
		if out, err := sh.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != bin+" "+tc.want {
			t.Fatalf("%s: %q (%v)", tc.bin, out, err)
		}
	}
}

// TestMicSinkCommandArgv: the sink runs the staged binary by absolute path, as
// the session user, over a TTY-less stdin stream.
func TestMicSinkCommandArgv(t *testing.T) {
	b := New()
	b.userCacheMu.Lock()
	b.userCache["cid123"] = "vscode"
	b.userCacheMu.Unlock()

	cmd, ok := b.MicSinkCommand("cid123")
	if !ok {
		t.Fatalf("devcontainer backend should support a mic sink")
	}
	if !b.SupportsMicSink() {
		t.Fatalf("SupportsMicSink must agree with MicSinkCommand")
	}
	want := []string{"docker", "exec", "-i", "-u", "vscode", "cid123", fleetlaunch.RemotePath, "mic", "sink"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("argv = %v, want %v", cmd.Args, want)
	}
}

// TestOutputSourceCommandArgv: the audio output's source runs the staged binary
// by absolute path, as the session user, over a TTY-less stdin stream.
func TestOutputSourceCommandArgv(t *testing.T) {
	b := New()
	b.userCacheMu.Lock()
	b.userCache["cid123"] = "vscode"
	b.userCacheMu.Unlock()

	cmd, ok := b.OutputSourceCommand("cid123")
	if !ok {
		t.Fatalf("devcontainer backend should support an output source")
	}
	want := []string{"docker", "exec", "-i", "-u", "vscode", "cid123", fleetlaunch.RemotePath, "output", "source"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("argv = %v, want %v", cmd.Args, want)
	}
}
