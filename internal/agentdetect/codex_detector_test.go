package agentdetect

import (
	"testing"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

func TestCodexThreadActivity(t *testing.T) {
	d := NewDetector(state.AgentToolCodex)
	c := backend.AllSessions{OK: true, ExtraFiles: map[string]string{
		ClaudeStateFilePath: "working 1", ClaudeStateDir + "/codex-12-42-a-state": "waiting 1",
		ClaudeStateDir + "/codex-13-43-b-state": "working 1",
	}, Sessions: map[string]backend.ScreenCapture{"misc": {OK: true, Content: "unrelated pane"}}}
	now := time.Now()
	if got := d.Detect(c, now); got != StateWorking {
		t.Fatal(got)
	}
	delete(c.ExtraFiles, ClaudeStateDir+"/codex-13-43-b-state")
	if got := d.Detect(c, now); got != StateWaiting {
		t.Fatal(got)
	}
	c.ExtraFiles[ClaudeStateDir+"/codex-12-42-a-state"] = "broken"
	d.Detect(c, now)
	c.Sessions["misc"] = backend.ScreenCapture{OK: true, Content: "different screen"}
	if got := d.Detect(c, now.Add(time.Second)); got != StateWorking {
		t.Fatal("lost legacy fallback", got)
	}
}
