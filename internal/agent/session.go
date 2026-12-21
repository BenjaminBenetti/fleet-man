package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// CurrentSession is the id of the conversation that process pid of the agent
// binary, started after since, is in now. It is "" for an agent that does not
// say, or has not yet.
func CurrentSession(binary string, pid int, since time.Time) string {
	for i := range agents {
		if agents[i].Binary == binary && agents[i].CurrentSession != nil {
			return agents[i].CurrentSession(pid, since)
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
func claudeSession(pid int, since time.Time) string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return ""
	}
	var rec struct {
		PID       int    `json:"pid"`
		SessionID string `json:"sessionId"`
		StartedAt int64  `json:"startedAt"`
	}
	// A process that was killed leaves its record, and its id may be used again.
	if json.Unmarshal(raw, &rec) != nil || rec.PID != pid || rec.StartedAt < since.UnixMilli() || !ValidSession(rec.SessionID) {
		return ""
	}
	return rec.SessionID
}
