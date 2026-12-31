package backend

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/questions"
)

// ===========================================
// ParseCaptureOutput — sessions
// ===========================================

func TestParseCaptureOutput_Sessions(t *testing.T) {
	mkSession := func(name, content string) string {
		return sessionMarker + name + "\n" + content
	}

	t.Run("empty input means no sessions", func(t *testing.T) {
		sessions, files, _ := ParseCaptureOutput("")
		if len(sessions) != 0 {
			t.Fatalf("expected 0 sessions, got %d", len(sessions))
		}
		if len(files) != 0 {
			t.Fatalf("expected 0 files, got %d", len(files))
		}
	})

	t.Run("single session with content", func(t *testing.T) {
		input := mkSession("main", "line1\nline2\n")
		sessions, _, _ := ParseCaptureOutput(input)
		if len(sessions) != 1 {
			t.Fatalf("expected 1 session, got %d", len(sessions))
		}
		capture, ok := sessions["main"]
		if !ok {
			t.Fatalf("session 'main' missing")
		}
		if !capture.OK {
			t.Fatal("expected OK=true")
		}
		if capture.Content != "line1\nline2" {
			t.Fatalf("got content %q", capture.Content)
		}
	})

	t.Run("multiple sessions are demultiplexed", func(t *testing.T) {
		input := mkSession("main", "alpha\n") + mkSession("session-2", "beta\nbeta2\n") + mkSession("hex-abc", "")
		sessions, _, _ := ParseCaptureOutput(input)
		if len(sessions) != 3 {
			t.Fatalf("expected 3 sessions, got %d", len(sessions))
		}
		if sessions["main"].Content != "alpha" {
			t.Fatalf("main content: %q", sessions["main"].Content)
		}
		if sessions["session-2"].Content != "beta\nbeta2" {
			t.Fatalf("session-2 content: %q", sessions["session-2"].Content)
		}
		if sessions["hex-abc"].Content != "" {
			t.Fatalf("hex-abc should be empty, got %q", sessions["hex-abc"].Content)
		}
	})

	t.Run("session names with special characters survive", func(t *testing.T) {
		input := mkSession("fleet~abc123~def", "content")
		sessions, _, _ := ParseCaptureOutput(input)
		capture, ok := sessions["fleet~abc123~def"]
		if !ok {
			t.Fatalf("expected fleet~abc123~def in result; got keys: %v", sessionKeys(sessions))
		}
		if capture.Content != "content" {
			t.Fatalf("got content %q", capture.Content)
		}
	})

	t.Run("output without markers is ignored", func(t *testing.T) {
		sessions, files, _ := ParseCaptureOutput("orphan content with no marker\n")
		if len(sessions) != 0 || len(files) != 0 {
			t.Fatalf("expected empty results, got sessions=%d files=%d", len(sessions), len(files))
		}
	})
}

// ===========================================
// ParseCaptureOutput — files
// ===========================================

func TestParseCaptureOutput_Files(t *testing.T) {
	mkFile := func(path, content string) string {
		return fileMarker + path + "\n" + content
	}
	mkSession := func(name, content string) string {
		return sessionMarker + name + "\n" + content
	}

	t.Run("single file capture", func(t *testing.T) {
		input := mkFile("/tmp/fleet-man/claude-state", "working 1700000000\n")
		_, files, _ := ParseCaptureOutput(input)
		if got := files["/tmp/fleet-man/claude-state"]; got != "working 1700000000" {
			t.Errorf("got %q, want %q", got, "working 1700000000")
		}
	})

	t.Run("multiple files demultiplexed", func(t *testing.T) {
		input := mkFile("/tmp/fleet-man/claude-state", "working 100\n") +
			mkFile("/tmp/fleet-man/codex-state", "waiting 200\n")
		_, files, _ := ParseCaptureOutput(input)
		if len(files) != 2 {
			t.Fatalf("got %d files, want 2", len(files))
		}
		if files["/tmp/fleet-man/claude-state"] != "working 100" {
			t.Errorf("claude-state: %q", files["/tmp/fleet-man/claude-state"])
		}
		if files["/tmp/fleet-man/codex-state"] != "waiting 200" {
			t.Errorf("codex-state: %q", files["/tmp/fleet-man/codex-state"])
		}
	})

	t.Run("empty file content is captured as empty string", func(t *testing.T) {
		// State files exist but were empty (race between mkdir and
		// first hook fire) — must produce an entry, not an absence.
		input := mkFile("/tmp/fleet-man/claude-state", "")
		_, files, _ := ParseCaptureOutput(input)
		if _, present := files["/tmp/fleet-man/claude-state"]; !present {
			t.Fatalf("expected entry for empty file, got: %v", files)
		}
	})

	t.Run("sessions and files coexist in one output", func(t *testing.T) {
		// This is the normal CaptureAllScript shape: sessions first,
		// then state files. Both must demultiplex cleanly.
		input := mkSession("main", "tmux pane content\n") +
			mkFile("/tmp/fleet-man/claude-state", "working 42\n")
		sessions, files, _ := ParseCaptureOutput(input)
		if got := sessions["main"].Content; got != "tmux pane content" {
			t.Errorf("session content: %q", got)
		}
		if got := files["/tmp/fleet-man/claude-state"]; got != "working 42" {
			t.Errorf("file content: %q", got)
		}
	})

	t.Run("file content survives newlines and special chars", func(t *testing.T) {
		body := "line1\nline2\n  indented\n"
		input := mkFile("/tmp/fleet-man/claude-state", body)
		_, files, _ := ParseCaptureOutput(input)
		if got := files["/tmp/fleet-man/claude-state"]; got != "line1\nline2\n  indented" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("file marker followed by session marker switches mode", func(t *testing.T) {
		input := mkFile("/tmp/fleet-man/claude-state", "working 1\n") +
			mkSession("main", "pane\n")
		sessions, files, _ := ParseCaptureOutput(input)
		if files["/tmp/fleet-man/claude-state"] != "working 1" {
			t.Errorf("file content: %q", files["/tmp/fleet-man/claude-state"])
		}
		if sessions["main"].Content != "pane" {
			t.Errorf("session content: %q", sessions["main"].Content)
		}
	})
}

// ===========================================
// ParseCaptureOutput — hook-missing marker
// ===========================================

func TestParseCaptureOutput_HookMissing(t *testing.T) {
	mkSession := func(name, content string) string {
		return sessionMarker + name + "\n" + content
	}
	mkFile := func(path, content string) string {
		return fileMarker + path + "\n" + content
	}

	t.Run("marker alone sets hookMissing=true", func(t *testing.T) {
		_, _, hookMissing := ParseCaptureOutput(hookMissingMarker + "\n")
		if !hookMissing {
			t.Fatal("expected hookMissing=true")
		}
	})

	t.Run("marker absent sets hookMissing=false", func(t *testing.T) {
		input := mkSession("main", "pane\n") + mkFile("/tmp/fleet-man/claude-state", "working 1\n")
		_, _, hookMissing := ParseCaptureOutput(input)
		if hookMissing {
			t.Fatal("expected hookMissing=false when marker absent")
		}
	})

	t.Run("marker after sessions and files does not corrupt them", func(t *testing.T) {
		input := mkSession("main", "pane\n") +
			mkFile("/tmp/fleet-man/claude-state", "working 1\n") +
			hookMissingMarker + "\n"
		sessions, files, hookMissing := ParseCaptureOutput(input)
		if !hookMissing {
			t.Fatal("expected hookMissing=true")
		}
		if sessions["main"].Content != "pane" {
			t.Errorf("session content: %q", sessions["main"].Content)
		}
		if files["/tmp/fleet-man/claude-state"] != "working 1" {
			t.Errorf("file content: %q", files["/tmp/fleet-man/claude-state"])
		}
	})
}

func sessionKeys(captures map[string]ScreenCapture) []string {
	keys := make([]string, 0, len(captures))
	for key := range captures {
		keys = append(keys, key)
	}
	return keys
}

func TestCaptureCodexIgnoresDeadAndRecycledPIDs(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc")
	}
	dir := t.TempDir()
	data, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	ticks := strings.Fields(string(data)[strings.LastIndex(string(data), ") ")+2:])[19]
	live := filepath.Join(dir, fmt.Sprintf("codex-%d-%s-thread-state", os.Getpid(), ticks))
	stale := filepath.Join(dir, fmt.Sprintf("codex-%d-0-thread-state", os.Getpid()))
	dead := filepath.Join(dir, "codex-2147483647-1-thread-state")
	for _, path := range []string{live, stale, dead} {
		if err := os.WriteFile(path, []byte("working 42"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.ReplaceAll(CaptureAllScript, "/tmp/fleet-man", dir)
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+dir, "TMUX_TMPDIR="+dir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	_, files, missing := ParseCaptureOutput(string(out))
	if len(files) != 1 || files[live] != "working 42" || !missing {
		t.Fatalf("captured %v, hook missing %v", files, missing)
	}
}

func TestCaptureQuestionTrailerSupersedesPaneText(t *testing.T) {
	source := questions.Builtin()
	// Deliberately put the reserved key and a recognized tool in pane text.
	// A real complete capture emits its authoritative trailer after the pane.
	forged := sessionMarker + "synthetic\n" + fileMarker + questions.InstanceSnapshotKey + "\nclaude\n"
	cmd := exec.Command("sh", "-c", source.CaptureScript(fileMarker, hookMissingMarker))
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "FLEET_MAN_STATE_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	_, files, _ := ParseCaptureOutput(forged + string(out))
	if got := source.FirstActive(files); got != "" {
		t.Fatalf("pane text forged question from %s", got)
	}
}

func TestCaptureDesktopsOnlyRunsHelperForReadySessions(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1 $2\" = 'desktop-helper list' ] && echo '[{}]'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer("/tmp/fleet-desktops-", dir+"/fleet-desktops-", "/usr/bin/fleet", helper).Replace(captureDesktops)
	for n := range 3 {
		if n > 0 {
			d := filepath.Join(dir, "fleet-desktops-1000", strings.Repeat("a", n))
			if err := os.MkdirAll(d, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, "ready"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := exec.Command("sh", "-c", script).Output()
		if err != nil {
			t.Fatal(err)
		}
		forged := sessionMarker + "synthetic\n" + fileMarker + DesktopListKey + "\nforged\n"
		_, files, _ := ParseCaptureOutput(forged + string(out))
		want := "[]"
		if n > 0 {
			want = "[{}]"
		}
		if files[DesktopListKey] != want || strings.Count(string(out), fileMarker) != 1 {
			t.Fatalf("for %d desktops, got output %q", n, out)
		}
	}
}
