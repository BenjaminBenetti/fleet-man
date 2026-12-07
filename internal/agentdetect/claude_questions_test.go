package agentdetect

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/claudequestion"
	"github.com/BenjaminBenetti/fleet-man/internal/questions"
)

func TestQuestionHookMigration(t *testing.T) {
	input := fmt.Appendf(nil, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/foreign"},{"type":"command","command":"%s PreToolUse"}]}]}}`, testScriptPath)
	first := mustInject(t, input)
	if !reflect.DeepEqual(first, mustInject(t, first)) {
		t.Fatal("repeated installation changed settings")
	}
	groups := eventGroups(t, hooksMap(t, parseRoot(t, first)), "PreToolUse")
	foreign := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "/foreign"}}}
	if len(groups) != 3 || !reflect.DeepEqual(groups[0], foreign) {
		t.Fatalf("want foreign matcher, legacy working hook, exact question hook; got %#v", groups)
	}
}

// Invoked by the staged-binary stand-in in TestQuestionLifecycle. Only the
// packaged binary path changes; the hook script, JSON reader and capture
// probe are production code. No model or real user home is involved.
func TestQuestionHelperProcess(t *testing.T) {
	if event := os.Getenv("FLEET_QUESTION_FIXTURE_EVENT"); event != "" {
		claudequestion.Record(event, os.Stdin)
		os.Exit(0)
	}
}

func TestQuestionLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the in-instance process identity is Linux /proc")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	home := t.TempDir()
	dir := filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv("FLEET_MAN_STATE_DIR", dir)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	socketDir, err := os.MkdirTemp("/tmp", "qtmux-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	t.Setenv("TMUX_TMPDIR", socketDir)
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	leftPane := tmux("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "left", "sleep 120")
	defer exec.Command("tmux", "kill-server").Run()
	rightPane := tmux("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "right", "sleep 120")
	visitDir, err := os.MkdirTemp("/tmp", "fleet-workflow-question-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(visitDir)
	t.Setenv("FLEET_WORKFLOW_CONTEXT", filepath.Join(visitDir, "context.json"))

	if err := NewClaudeProvisioner(&localExecutor{home: home}).Provision(); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, FleetManScriptSuffix)
	settings, err := os.ReadFile(filepath.Join(home, settingsSuffix))
	if err != nil {
		t.Fatal(err)
	}
	groups := hooksMap(t, parseRoot(t, settings))
	executable, _ := os.Executable()
	shim := filepath.Join(home, "fleet-fixture")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nexport FLEET_QUESTION_FIXTURE_EVENT=\"$2\"\nexec "+backend.ShellQuote(executable)+" -test.run='^TestQuestionHelperProcess$'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(strings.ReplaceAll(string(ClaudeHookScript), "/usr/bin/fleet", backend.ShellQuote(shim))), 0755); err != nil {
		t.Fatal(err)
	}
	// This process is /bin/sh, whose synthetic executable name exercises
	// ancestor discovery identically to a native CLI. Keeping it alive
	// across callbacks lets the fixture test unexpected exits, too.
	fixture := filepath.Join(home, "claude")
	if err := os.Symlink("/bin/sh", fixture); err != nil {
		t.Fatal(err)
	}
	owner := exec.Command(fixture, "-c", `while IFS= read -r cmd; do sh -c "$cmd"; printf 'done\n'; done`)
	owner.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
	owner.Stderr = os.Stderr
	stdin, err := owner.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := owner.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = owner.Wait() }()
	reader := bufio.NewReader(stdout)
	const sentinel = "private-fixture-text"
	fire := func(event, session, prompt, tool, id, pane string) {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"hook_event_name": event, "tool_name": tool, "tool_use_id": id,
			"session_id": session, "prompt_id": prompt, "notification_type": tool,
			"tool_input":    map[string]any{"tool_name": "AskUserQuestion", "session_id": "spoof", "tool_use_id": "spoof", "questions": []string{sentinel}},
			"tool_response": sentinel, "message": sentinel, "prompt": sentinel,
			"tool_calls": []map[string]string{{"tool_name": tool, "tool_use_id": id}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range eventGroups(t, groups, event) {
			group := entry.(map[string]any)
			matcher := group["matcher"].(string)
			if matcher != "*" && !regexp.MustCompile(matcher).MatchString(tool) {
				continue
			}
			for _, h := range group["hooks"].([]any) {
				command := h.(map[string]any)["command"].(string)
				_, err := fmt.Fprintf(stdin, "printf %%s %s | TMUX_PANE=%s %s\n", backend.ShellQuote(string(data)), backend.ShellQuote(pane), command)
				if err != nil {
					t.Fatal(err)
				}
				// Exactly the harness acknowledgement. A hook printing an
				// answer, a decision or a diagnostic fails this fixture.
				if ack, err := reader.ReadString('\n'); err != nil || ack != "done\n" {
					t.Fatalf("hook emitted output: %q (%v)", ack, err)
				}
			}
		}
	}
	sources := questions.Builtin()
	report := func(session string) []questions.Question {
		t.Helper()
		out, err := exec.Command("sh", "-c", sources.VisitScript(visitDir, session)).CombinedOutput()
		if err != nil {
			t.Fatalf("question probe: %v: %s", err, out)
		}
		return sources.Parse(string(out))
	}
	expect := func(session string, total, active int) []questions.Question {
		t.Helper()
		rows := report(session)
		got := 0
		for _, q := range rows {
			if q.Active {
				got++
			}
		}
		if len(rows) != total || got != active {
			t.Fatalf("%s questions = %+v, want %d total / %d active", session, rows, total, active)
		}
		return rows
	}
	target := func(session string, q questions.Question, want bool) {
		t.Helper()
		err := exec.Command("sh", "-c", sources.TargetScript(session, q.Pane, q.ID)).Run()
		if (err == nil) != want {
			t.Fatalf("target %+v in %s: %v, want live=%v", q, session, err, want)
		}
	}
	row := func(want bool) {
		t.Helper()
		scratch := filepath.Join(home, "empty", "fleet-man")
		script := strings.ReplaceAll(backend.CaptureAllScriptWithQuestions(sources), "for f in /tmp/fleet-man/*-state", "for f in "+backend.ShellQuote(scratch)+"/*-state")
		out, err := exec.Command("sh", "-c", script).Output()
		if err != nil {
			t.Fatal(err)
		}
		_, files, missing := backend.ParseCaptureOutput(string(out))
		// The fixture installs just Claude's hooks; the auggie check
		// correctly asks for repair. The question marker is independent.
		if !missing || (sources.FirstActive(files) == "claude") != want {
			t.Fatalf("capture flags %+v", files)
		}
	}
	const ask = "AskUserQuestion"
	fire("PreToolUse", "s1", "turn1", "Bash", "unrelated", leftPane)
	fire("Notification", "s1", "turn1", "permission_prompt", "", leftPane)
	expect("left", 0, 0)
	row(false)
	fire("PreToolUse", "s1", "turn1", ask, "first", leftPane)
	first := expect("left", 1, 1)[0]
	target("left", first, true)
	target("right", first, false)
	row(true)
	fire("PreToolUse", "s1", "turn1", ask, "first", leftPane)
	fire("PreToolUse", "s2", "other", ask, "other", rightPane)
	fire("PostToolUse", "s1", "turn1", "Bash", "unrelated", leftPane)
	fire("Notification", "s1", "turn1", "permission_prompt", "", leftPane)
	expect("left", 1, 1)
	expect("right", 1, 1)
	fire("PostToolUse", "s1", "turn1", ask, "first", leftPane)
	target("left", first, false)
	fire("PreToolUse", "s1", "turn1", ask, "second", leftPane)
	fire("PostToolUse", "s1", "turn1", ask, "first", leftPane)
	fire("PreToolUse", "s1", "turn1", ask, "first", leftPane)
	expect("left", 2, 1)
	fire("PostToolUseFailure", "s1", "turn1", ask, "second", leftPane)
	expect("left", 2, 0)
	row(true)
	fire("SessionEnd", "s2", "", "", "", rightPane)
	row(false)
	fire("PreToolUse", "s1", "turn1", ask, "third", leftPane)
	fire("UserPromptSubmit", "s1", "turn2", "", "", leftPane)
	fire("PreToolUse", "s1", "turn2", ask, "fourth", leftPane)
	fire("UserPromptSubmit", "s1", "turn1", "", "", leftPane)
	fire("Stop", "s1", "turn1", "", "", leftPane)
	expect("left", 4, 1)
	fire("PostToolBatch", "s1", "turn2", ask, "fourth", leftPane)
	expect("left", 4, 0)
	fire("PreToolUse", "s1", "turn3", ask, "fifth", leftPane)
	fire("Stop", "s1", "turn3", "", "", leftPane)
	expect("left", 5, 0)
	// An old submit can be replayed after its question was already answered
	// (there was no longer a live question when the old turn stopped).
	fire("PreToolUse", "s1", "answer-early", ask, "old-answered", leftPane)
	fire("PostToolUse", "s1", "answer-early", ask, "old-answered", leftPane)
	fire("PreToolUse", "s1", "later-turn", ask, "later", leftPane)
	fire("UserPromptSubmit", "s1", "answer-early", "", "", leftPane)
	expect("left", 7, 1)
	fire("StopFailure", "s1", "later-turn", "", "", leftPane)
	expect("left", 7, 0)
	fire("PreToolUse", "s2", "turn4", ask, "dead", rightPane)
	last := expect("right", 2, 1)[1]
	// Interrupt closes only its own prompt, even with another session waiting.
	fire("PreToolUse", "s1", "cancelled", ask, "interrupted", leftPane)
	fire("Interrupt", "s1", "later-turn", "", "", leftPane)
	expect("left", 8, 1)
	fire("Interrupt", "s1", "cancelled", "", "", leftPane)
	expect("left", 8, 0)
	fire("PreToolUse", "s1", "cancelled", ask, "late", leftPane)
	expect("left", 8, 0)
	expect("right", 2, 1)
	tmux("kill-session", "-t", "=right")
	tmux("new-session", "-d", "-s", "right", "sleep 120")
	expect("right", 2, 0)
	target("right", last, false)
	row(false)
	for _, root := range []string{dir, visitDir} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			if bytes.Contains(b, []byte(sentinel)) || bytes.Contains(b, []byte("AskUserQuestion")) {
				t.Errorf("hook content persisted in %s", d.Name())
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
