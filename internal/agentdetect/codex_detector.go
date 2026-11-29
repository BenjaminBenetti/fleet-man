package agentdetect

import (
	"strings"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

// Codex can run several threads in an instance. Any working thread wins.
// Older Codex versions and users who disable hooks retain pane detection.
type codexDetector struct{ fallback *TmuxPaneChangeDetector }

func (d *codexDetector) Detect(capture backend.AllSessions, now time.Time) State {
	seen := false
	for path, content := range capture.ExtraFiles {
		if !strings.HasPrefix(path, ClaudeStateDir+"/codex-") || !strings.HasSuffix(path, "-state") {
			continue
		}
		reading, ok := ParseClaudeStateFile(content)
		if !ok {
			continue
		}
		if reading.State == StateWorking {
			return StateWorking
		}
		seen = true
	}
	if seen {
		return StateWaiting
	}
	// The process probe found Codex even if it is running outside tmux.
	if len(capture.Sessions) == 0 {
		return StateWaiting
	}
	return d.fallback.Detect(capture, now)
}
