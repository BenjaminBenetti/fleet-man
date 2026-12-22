package agent

import (
	"fmt"
	"os/exec"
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
	// Tell are the arguments, ahead of all others, that have the agent say which
	// conversation it is in, when it does not by itself.
	Tell []string
	// CurrentSession is the id of the conversation the agent's process is in now;
	// "" when it does not say.
	CurrentSession func(Process) string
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
		// It takes no id for a new conversation, but can show its own as the
		// terminal's title. One that was in another folder goes on there, unasked.
		Tell:           []string{"-c", `tui.terminal_title=["thread-id"]`},
		Resume:         func(id string) []string { return []string{"resume", "-c", `tui.resume_cwd="session"`, id} },
		CurrentSession: codexSession,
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

// agentNamed returns the agent of that name, or without one the first available.
func agentNamed(name string) (*agentEntry, error) {
	if name == "" {
		return findAgentEntry()
	}
	for i := range agents {
		if agents[i].Name != name {
			continue
		}
		if _, err := exec.LookPath(agents[i].Binary); err != nil {
			return nil, fmt.Errorf("%s is not installed: there is no %s on PATH", name, agents[i].Binary)
		}
		return &agents[i], nil
	}
	return nil, fmt.Errorf("unknown coding agent %q", name)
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
