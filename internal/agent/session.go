package agent

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Process is an agent that runs in a terminal.
type Process struct {
	PID int
	// Since is a time just before it was started.
	Since time.Time
	// Title is what it last set the terminal's title to.
	Title string
}

// CurrentSession is the id of the conversation that p, of the agent binary, is
// in now. It is "" for an agent that does not say, or has not yet.
func CurrentSession(binary string, p Process) string {
	for i := range agents {
		if agents[i].Binary == binary && agents[i].CurrentSession != nil {
			return agents[i].CurrentSession(p)
		}
	}
	return ""
}

// ValidSession reports whether id is a conversation's: a UUID as it is usually
// written, which nothing takes for a flag or a path.
func ValidSession(id string) bool {
	return len(id) == 36 && uuid.Validate(id) == nil
}

// claudeSession reads the record a running Claude Code keeps of itself, which
// follows it to another conversation (/clear, /resume) and is gone once it
// exits. The file is not a documented one: whatever is off about it is "".
func claudeSession(p Process) string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(p.PID)+".json"))
	if err != nil {
		return ""
	}
	var rec struct {
		PID       int    `json:"pid"`
		SessionID string `json:"sessionId"`
		StartedAt int64  `json:"startedAt"`
	}
	// A process that was killed leaves its record, and its id may be used again.
	if json.Unmarshal(raw, &rec) != nil || rec.PID != p.PID || rec.StartedAt < p.Since.UnixMilli() || !ValidSession(rec.SessionID) {
		return ""
	}
	return rec.SessionID
}

const (
	// codexMinID is how much of an id must be left in a title: the time of a
	// UUIDv7 and 40 of its random bits.
	codexMinID = 24
	// codexMetaLimit bounds the first line of a conversation's file, which has
	// the agent's instructions, too.
	codexMetaLimit = 4 << 20
)

// codexSession finds the conversation whose id Codex shows as the terminal's
// title (see Tell). It cuts the id short there ("01a29af4-6e1d-7080-8cf8-44a56..."),
// so the rest is from the name of the conversation's file. That is there once
// something was said, before which there is nothing to resume. No other
// conversation is ever taken for it: without exactly one that fits it is "".
func codexSession(p Process) string {
	prefix := strings.TrimRight(p.Title, ".…")
	if len(prefix) < codexMinID || len(prefix) > 36 || strings.Trim(prefix, "0123456789abcdef-") != "" {
		return ""
	}
	// Files are in a folder of the day, by the clock of wherever it was, that
	// the conversation began; a UUIDv7 starts with that time.
	ms, err := strconv.ParseInt(prefix[:8]+prefix[9:13], 16, 64)
	if err != nil || prefix[14] != '7' {
		return ""
	}
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".codex")
	}
	found := ""
	for day := -1; day <= 1; day++ {
		folder := filepath.Join(dir, "sessions", time.UnixMilli(ms).UTC().AddDate(0, 0, day).Format("2006/01/02"))
		files, _ := os.ReadDir(folder)
		for _, f := range files {
			name, ok := strings.CutSuffix(f.Name(), ".jsonl")
			if !ok || !strings.HasPrefix(name, "rollout-") || len(name) < 36 {
				continue
			}
			id := name[len(name)-36:]
			if !strings.HasPrefix(id, prefix) || !ValidSession(id) || id == found {
				continue
			}
			if found != "" || !codexOwn(filepath.Join(folder, f.Name()), id) {
				return ""
			}
			found = id
		}
	}
	return found
}

// codexOwn reports whether the file is of conversation id and the user's own:
// the title is a subagent's while the user looks at that one.
func codexOwn(path, id string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, codexMetaLimit)).ReadBytes('\n')
	if err != nil {
		return false // not all written yet
	}
	var rec struct {
		Type    string `json:"type"`
		Payload struct {
			ID           string `json:"id"`
			Parent       string `json:"parent_thread_id"`
			ThreadSource string `json:"thread_source"`
		} `json:"payload"`
	}
	return json.Unmarshal(line, &rec) == nil && rec.Type == "session_meta" && rec.Payload.ID == id &&
		rec.Payload.Parent == "" && (rec.Payload.ThreadSource == "" || rec.Payload.ThreadSource == "user")
}
