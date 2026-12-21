package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentSession(t *testing.T) {
	const id = "7e490260-e525-471b-8e17-10f8dc23e4bc"
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if err := os.Mkdir(filepath.Join(dir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	since := time.Now()
	record := func(pid int, session string, at time.Time) string {
		return fmt.Sprintf(`{"pid": %d, "sessionId": %q, "startedAt": %d}`, pid, session, at.UnixMilli())
	}
	for name, tc := range map[string]struct{ body, want string }{
		"its record":             {record(42, id, since.Add(time.Second)), id},
		"no record":              {"", ""},
		"half a record":          {`{"pid": 42, "sess`, ""},
		"not a UUID":             {record(42, "--help", since.Add(time.Second)), ""},
		"another process's":      {record(43, id, since.Add(time.Second)), ""},
		"of the pid's last user": {record(42, id, since.Add(-time.Hour)), ""},
	} {
		path := filepath.Join(dir, "sessions", "42.json")
		_ = os.Remove(path)
		if tc.body != "" {
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := CurrentSession("claude", 42, since); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if got := CurrentSession("codex", 42, since); got != "" {
		t.Errorf("codex does not say, yet: %q", got)
	}
}
