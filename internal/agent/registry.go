package agent

import (
	"fmt"
	"os/exec"
	"time"
)

// agentEntry describes a coding agent CLI binary and how to invoke it.
type agentEntry struct {
	Name   string
	Binary string
	Args   func(prompt string) []string
	// Skill makes a prompt load one of the agent's installed skills first, where
	// its prompts can.
	Skill func(skill, prompt string) string
	// NewSession are the arguments, ahead of the prompt, that give a new
	// conversation an id, and Resume those that go on with one. Nil for an agent
	// that cannot.
	NewSession func(id string) []string
	Resume     func(id string) []string
	// CurrentSession is the id of the conversation the agent's process pid,
	// started after since, is in now; "" when it does not say.
	CurrentSession func(pid int, since time.Time) string
}

// agents lists coding agents in priority order.
var agents = []agentEntry{
	{
		Name:           "Claude Code",
		Binary:         "claude",
		Args:           func(prompt string) []string { return []string{prompt} },
		Skill:          func(skill, prompt string) string { return "/" + skill + " " + prompt },
		NewSession:     func(id string) []string { return []string{"--session-id", id} },
		Resume:         func(id string) []string { return []string{"--resume", id} },
		CurrentSession: claudeSession,
	},
	{
		Name:   "Codex",
		Binary: "codex",
		Args:   func(prompt string) []string { return []string{prompt} },
	},
	{
		Name:   "Gemini",
		Binary: "gemini",
		Args:   func(prompt string) []string { return []string{prompt} },
	},
	{
		Name:   "Copilot",
		Binary: "copilot",
		Args:   func(prompt string) []string { return []string{prompt} },
	},
}

// findAgentEntry returns the first available agent entry.
func findAgentEntry() (*agentEntry, error) {
	for i := range agents {
		if _, err := exec.LookPath(agents[i].Binary); err == nil {
			return &agents[i], nil
		}
	}
	return nil, fmt.Errorf("no coding agent found on PATH (tried: claude, codex, gemini, copilot)")
}
