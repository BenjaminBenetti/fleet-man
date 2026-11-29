//go:build linux

package codexintegration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Re-exec the test binary below a shell named codex. The helper runs under
// the same parent identity as a real hook without requiring Codex or an API.
func TestHookLifecycle(t *testing.T) {
	if dir := os.Getenv("FLEET_CODEX_HOOK_TEST_DIR"); dir != "" {
		thread := "11111111-2222-4333-8444-555555555555"
		for _, step := range []struct{ event, source, want string }{
			{"SessionStart", "startup", "waiting"}, {"UserPromptSubmit", "", "working"},
			{"SessionStart", "compact", "working"}, {"PreToolUse", "", "working"},
			{"PermissionRequest", "", "waiting"}, {"PostToolUse", "", "working"},
			{"Stop", "", "waiting"}, {"UserPromptSubmit", "", "working"}, {"Interrupt", "", "waiting"},
			{"SessionEnd", "", ""},
		} {
			in := fmt.Sprintf(`{"hook_event_name":%q,"session_id":%q,"source":%q}`, step.event, thread, step.source)
			if err := Record(strings.NewReader(in), dir); err != nil {
				t.Fatal(err)
			}
			paths, _ := filepath.Glob(filepath.Join(dir, "codex-*-state"))
			if step.want == "" {
				if len(paths) != 0 {
					t.Fatal("SessionEnd left state")
				}
				continue
			}
			if len(paths) != 1 {
				t.Fatalf("%s: %v", step.event, paths)
			}
			data, err := os.ReadFile(paths[0])
			if err != nil || !strings.HasPrefix(string(data), step.want+" ") {
				t.Fatalf("%s: %q, %v", step.event, data, err)
			}
		}
		return
	}
	dir := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no shell")
	}
	cli := filepath.Join(dir, "codex")
	if err := os.Symlink(shell, cli); err != nil {
		t.Fatal(err)
	}
	test, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(cli, "-c", `"$1" -test.run '^TestHookLifecycle$'; exit $?`, "sh", test)
	cmd.Env = append(os.Environ(), "FLEET_CODEX_HOOK_TEST_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
