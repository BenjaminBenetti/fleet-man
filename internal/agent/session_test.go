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
		if got := CurrentSession("claude", Process{PID: 42, Since: since}); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if got := CurrentSession("gemini", Process{PID: 42, Since: since}); got != "" {
		t.Errorf("gemini does not say: %q", got)
	}
}

func TestCodexSession(t *testing.T) {
	const (
		id = "01a29af4-6e1d-7080-8cf8-44a5628b922a" // began 2026-12-21T23:33:59Z
		// What differs only in what the title leaves out.
		twin  = "01a29af4-6e1d-7080-8cf8-44a56fffffff"
		title = "01a29af4-6e1d-7080-8cf8-44a56..."
	)
	meta := func(id, more string) string {
		return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q%s}}`+"\n", id, more)
	}
	file := func(id string) string { return "rollout-2026-12-21T17-33-59-" + id + ".jsonl" }
	for name, tc := range map[string]struct {
		title string
		files map[string]string // by path under sessions
		want  string
	}{
		"its file":                   {title, map[string]string{"2026/12/21/" + file(id): meta(id, `,"thread_source":"user"`)}, id},
		"an id that is not cut":      {id, map[string]string{"2026/12/21/" + file(id): meta(id, "")}, id},
		"of the next day, elsewhere": {title, map[string]string{"2026/12/22/" + file(id): meta(id, "")}, id},
		"nothing said yet":           {title, nil, ""},
		"only another's":             {title, map[string]string{"2026/12/21/" + file("01a29af4-ce8a-7e53-83d3-8aec5dca83e9"): meta("01a29af4-ce8a-7e53-83d3-8aec5dca83e9", "")}, ""},
		"two that fit":               {title, map[string]string{"2026/12/21/" + file(id): meta(id, ""), "2026/12/21/" + file(twin): meta(twin, "")}, ""},
		"a subagent's":               {title, map[string]string{"2026/12/21/" + file(id): meta(id, `,"parent_thread_id":"`+twin+`"`)}, ""},
		"a review's":                 {title, map[string]string{"2026/12/21/" + file(id): meta(id, `,"thread_source":"guardian_review"`)}, ""},
		"half a file":                {title, map[string]string{"2026/12/21/" + file(id): `{"type":"session_meta","pay`}, ""},
		"a file of another":          {title, map[string]string{"2026/12/21/" + file(id): meta(twin, "")}, ""},
		"no title":                   {"", map[string]string{"2026/12/21/" + file(id): meta(id, "")}, ""},
		"another title":              {"Fix the build", map[string]string{"2026/12/21/" + file(id): meta(id, "")}, ""},
		"too little of an id":        {"01a29af4-6e1d...", map[string]string{"2026/12/21/" + file(id): meta(id, "")}, ""},
	} {
		dir := t.TempDir()
		t.Setenv("CODEX_HOME", dir)
		for path, body := range tc.files {
			path = filepath.Join(dir, "sessions", path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := CurrentSession("codex", Process{Title: tc.title}); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
