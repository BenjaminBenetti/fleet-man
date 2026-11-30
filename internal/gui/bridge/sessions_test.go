package bridge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The programs of a pane are its foreground ones, and what tmux names where
// there is no ps that can list them.
func TestFrontScript(t *testing.T) {
	const tmux = `[ "$*" = "display-message -p -t =a~b: #{pane_tty} #{pane_current_command}" ] || { echo "can't find pane: $*" >&2; exit 1; }
echo "/dev/pts/3 bash"`
	for _, tc := range []struct{ name, tmux, ps, want string }{
		{"listed", tmux, `[ "$*" = "-o stat=,comm= -t pts/3" ] && printf 'Ss bash\nSl+ sh\nSl+ claude\n'`, "sh claude bash"},
		{"no ps", tmux, `echo "unrecognized option" >&2; exit 1`, "bash"},
		{"no pane", `echo "can't find pane" >&2; exit 1`, `:`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range map[string]string{"tmux": tc.tmux, "ps": tc.ps} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("sh", "-c", fmt.Sprintf(frontScript, "'=a~b:'"))
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, err := cmd.Output()
			if tc.want == "" {
				if err == nil || !strings.Contains(string(out), "can't find pane") {
					t.Fatalf("%q, %v", out, err)
				}
				return
			}
			if got := strings.Join(strings.Fields(string(out)), " "); err != nil || got != tc.want {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
