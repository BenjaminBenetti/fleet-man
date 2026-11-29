package codexintegration

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
	"github.com/google/uuid"
)

// A separate file per thread prevents an idle session from masking a busy
// sibling. The capture script ignores orphan files after a crash or PID reuse.
func Record(input io.Reader, dir string) error {
	var event struct {
		Name    string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Source  string `json:"source"`
	}
	if err := json.NewDecoder(input).Decode(&event); err != nil {
		return err
	}
	id, err := uuid.Parse(event.Session)
	if err != nil {
		return err
	}
	state := ""
	switch event.Name {
	case "UserPromptSubmit", "PreToolUse", "PostToolUse":
		state = "working"
	case "SessionStart":
		if event.Source == "compact" {
			return nil
		}
		state = "waiting"
	case "PermissionRequest", "Stop", "Interrupt":
		state = "waiting"
	case "SessionEnd":
	default:
		return nil
	}
	pid, start, err := codexOwner(os.Getppid())
	if err != nil {
		return err
	}
	path := filepath.Join(dir, fmt.Sprintf("codex-%d-%s-%s-state", pid, start, id))
	if state == "" {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(fmt.Sprintf("%s %d\n", state, time.Now().Unix())), 0644)
}

// Hooks can run through an intermediate shell. Find the Codex process and
// record Linux stat field 22 (start ticks), which survives exec and identifies
// this process even after the kernel recycles its PID.
func codexOwner(pid int) (int, string, error) {
	for pid > 0 {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return 0, "", err
		}
		line := string(data)
		end := strings.LastIndex(line, ") ")
		if end < 0 {
			break
		}
		_, name, _ := strings.Cut(line[:end], "(")
		stat := strings.Fields(line[end+2:])
		if len(stat) < 20 {
			break
		}
		if name == "codex" || strings.HasPrefix(name, "codex-") {
			return pid, stat[19], nil
		}
		pid, err = strconv.Atoi(stat[1])
		if err != nil {
			return 0, "", err
		}
	}
	return 0, "", errors.New("no Codex parent process")
}
