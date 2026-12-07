package claudequestion

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/atomicfile"
)

type questionTool struct {
	Tool string `json:"tool_name"`
	ID   string `json:"tool_use_id"`
}

type questionEvent struct {
	questionTool
	Event        string         `json:"hook_event_name"`
	Session      string         `json:"session_id"`
	Prompt       string         `json:"prompt_id"`
	Notification string         `json:"notification_type"`
	Calls        []questionTool `json:"tool_calls"`
}

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

const maxRecentQuestions = 128

// The bounded lists contain only digests and terminal identifiers. Readers
// see a complete generation at once even while another hook is running.
func rememberLine(path, line string) bool {
	data, err := readRecent(path)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		lines = nil
	}
	if slices.Contains(lines, line) {
		return true
	}
	lines = append(lines, line)
	if len(lines) > maxRecentQuestions {
		lines = lines[len(lines)-maxRecentQuestions:]
	}
	return atomicfile.Write(path, []byte(strings.Join(lines, "\n")+"\n"), 0600) == nil
}

// claudeOwner follows parent PIDs through intermediate hook shells. Node
// installations are recognized by their launcher only. Prompt arguments and
// transcripts are never consulted.
func claudeOwner() (string, string) {
	for pid := os.Getppid(); pid > 1; {
		name, fields := processStat(pid)
		if fields == nil {
			break
		}
		dir := fmt.Sprintf("/proc/%d", pid)
		exe, _ := os.Readlink(dir + "/exe")
		native := strings.HasSuffix(filepath.Dir(exe), "/claude/versions")
		node := (name == "node" || name == "nodejs") && claudeNode(dir)
		if native || node || name == "claude" || name == "claude-code" {
			return strconv.Itoa(pid), fields[19]
		}
		pid, _ = strconv.Atoi(fields[1])
	}
	return "", ""
}

// Linux stat field 22 identifies a process incarnation even if its PID is
// recycled. A parenthesized comm can contain spaces and closing parentheses.
func processStat(pid int) (string, []string) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	end := strings.LastIndex(string(b), ") ")
	if err != nil || end < 0 {
		return "", nil
	}
	_, name, _ := strings.Cut(string(b[:end]), "(")
	fields := strings.Fields(string(b[end+2:]))
	if len(fields) < 20 || fields[0] == "Z" {
		return "", nil
	}
	return name, fields
}

func claudeNode(dir string) bool {
	f, err := os.Open(dir + "/cmdline")
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReader(io.LimitReader(f, 8192))
	if _, err := r.ReadString(0); err != nil {
		return false
	}
	arg, err := r.ReadString(0)
	arg = strings.TrimSuffix(arg, "\x00")
	return err == nil && (filepath.Base(arg) == "claude" || strings.HasSuffix(arg, "/claude-code/cli.js"))
}

// Record is a passive observer. The caller always returns
// success to Claude, including on malformed input and unsupported platforms.
func Record(event string, input io.Reader) {
	defer func() { _, _ = io.Copy(io.Discard, input) }()
	var e questionEvent
	if err := json.NewDecoder(io.LimitReader(input, 16<<20)).Decode(&e); err != nil || e.Event != event || e.Session == "" {
		return
	}
	if e.Event == "Notification" && e.Notification != "idle_prompt" {
		return
	}
	pid, ticks := claudeOwner()
	if pid == "" {
		return
	}
	dir := os.Getenv("FLEET_MAN_STATE_DIR")
	if dir == "" {
		dir = "/tmp/fleet-man"
	}
	dir = filepath.Join(dir, "claude-questions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	// The directory itself is the lock: its inode is stable across atomic
	// file replacements. Concurrent tools and sessions cannot lose updates.
	lock, err := os.Open(dir)
	if err != nil {
		return
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX) != nil {
		return
	}
	owner := digest(pid, ticks, e.Session)
	prompt := digest(e.Prompt)
	done := filepath.Join(dir, "closed")
	turns := filepath.Join(dir, "turns")
	turn := digest(owner, prompt)
	if e.Prompt != "" && e.Event == "UserPromptSubmit" && remembered(turns, "asked "+turn) {
		// Submission precedes every tool use in its turn. Seeing it after
		// that turn's question is a replay, even if the answer came early.
		return
	}
	if e.Prompt != "" && (e.Event == "UserPromptSubmit" || e.Event == "PreToolUse") && remembered(turns, "ended "+turn) {
		return
	}
	finish := func(id string) {
		if rememberLine(done, id) {
			_ = os.Remove(filepath.Join(dir, "live-"+id))
		}
	}
	switch e.Event {
	case "PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionDenied":
		if e.Tool != "AskUserQuestion" || e.ID == "" {
			return
		}
		id := digest(owner, e.ID)
		if e.Event != "PreToolUse" {
			finish(id)
			return
		}
		if remembered(done, id) {
			return
		}
		if e.Prompt != "" {
			rememberLine(turns, "asked "+turn)
		}
		reapDeadQuestions(dir)
		startClaudeQuestion(dir, owner, prompt, id, pid, ticks)
	case "PostToolBatch":
		for _, call := range e.Calls {
			if call.Tool == "AskUserQuestion" && call.ID != "" {
				finish(digest(owner, call.ID))
			}
		}
	case "UserPromptSubmit", "Notification", "Stop", "Interrupt", "StopFailure", "SessionEnd":
		files, _ := filepath.Glob(filepath.Join(dir, "live-*"))
		for _, file := range files {
			b, err := os.ReadFile(file)
			fields := strings.Fields(string(b))
			if err != nil || len(fields) != 7 || fields[5] != owner {
				continue
			}
			if e.Prompt != "" && e.Event != "SessionEnd" {
				// A turn-ending event belongs to its prompt; a new prompt
				// clears only previous turns. Repeated callbacks are safe.
				same := fields[6] == prompt
				if same == (e.Event == "UserPromptSubmit") {
					continue
				}
			}
			if e.Prompt != "" && (e.Event == "UserPromptSubmit" || e.Event == "Stop" || e.Event == "Interrupt" || e.Event == "StopFailure") {
				rememberLine(turns, "ended "+digest(owner, fields[6]))
			}
			finish(strings.TrimPrefix(filepath.Base(file), "live-"))
		}
	}
}

// Metadata has a fixed upper bound. Don't import other files through a
// symlink or copy an unexpected oversized spool into a new state file.
func readRecent(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return nil, os.ErrInvalid
	}
	return os.ReadFile(path)
}

func remembered(path, line string) bool {
	data, _ := readRecent(path)
	return strings.Contains("\n"+string(data), "\n"+line+"\n")
}

// An abrupt process exit need not deliver SessionEnd. Capture ignores stale
// owners immediately; remove their files when the next question arrives.
func reapDeadQuestions(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, "live-*"))
	for _, file := range files {
		b, err := os.ReadFile(file)
		fields := strings.Fields(string(b))
		if err != nil || len(fields) != 7 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid < 1 {
			continue
		}
		_, parts := processStat(pid)
		if parts == nil || parts[19] != fields[1] {
			_ = os.Remove(file)
		}
	}
}

var visitContextPath = regexp.MustCompile(`^/tmp/fleet-workflow-[a-zA-Z0-9_~-]+/context\.json$`)

func startClaudeQuestion(dir, owner, prompt, id, pid, ticks string) {
	session, pane, panePID, name := "-", "-", "-", ""
	if p := os.Getenv("TMUX_PANE"); tmuxPaneID.MatchString(p) {
		b, err := exec.Command("tmux", "display-message", "-p", "-t", p, "#{session_id} #{pane_id} #{pane_pid} #{session_name}").Output()
		f := strings.SplitN(strings.TrimSuffix(string(b), "\n"), " ", 4)
		if err != nil || len(f) != 4 || f[1] != p {
			return
		}
		session, pane, panePID, name = f[0], f[1], f[2], f[3]
	}
	path := filepath.Join(dir, "live-"+id)
	row := fmt.Sprintf("%s %s %s %s %s %s %s\n", pid, ticks, session, pane, panePID, owner, prompt)
	if err := atomicfile.Write(path, []byte(row), 0600); err != nil {
		return
	}
	// The launch wrapper already exports this visit-specific path. Standalone
	// sessions have no spool. Never open the context, input or output itself.
	ctx := os.Getenv("FLEET_WORKFLOW_CONTEXT")
	if visitContextPath.MatchString(ctx) && pane != "-" && !strings.ContainsAny(name, " \t\r\n") {
		rememberLine(filepath.Join(filepath.Dir(ctx), "claude-questions"), strings.Join([]string{id, pane, name}, " "))
	}
}
