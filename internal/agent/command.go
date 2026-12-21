package agent

import (
	"fmt"
	"os/exec"
	"slices"
)

// CommandWithPrompt returns an unstarted *exec.Cmd that invokes the first
// available coding agent with the given prompt.
// The caller is responsible for attaching I/O (e.g. via tea.ExecProcess).
func CommandWithPrompt(prompt string) (*exec.Cmd, error) {
	agent, err := findAgentEntry()
	if err != nil {
		return nil, err
	}
	return exec.Command(agent.Binary, agent.Args(prompt)...), nil
}

// Session is the conversation an agent is started in: a new one that gets the
// id, or with Resume the one that has it. Without an id the agent picks its own.
// An id is one agent's: Agent is its name, or empty for the first available.
type Session struct {
	Agent  string
	ID     string
	Resume bool
}

// CommandWithSkill is CommandWithPrompt with one of the agent's installed
// skills loaded ahead of the prompt, in conversation s. An agent that fleet
// installs no skills for gets the prompt as it is, and one that takes no id
// starts without it. A conversation that is resumed has had its prompt; an
// agent that cannot resume one is an error, never a new conversation.
func CommandWithSkill(skill, prompt string, s Session) (*exec.Cmd, error) {
	agent, err := agentNamed(s.Agent)
	if err != nil {
		return nil, err
	}
	if s.Resume {
		if agent.Resume == nil || s.ID == "" {
			return nil, fmt.Errorf("%s cannot resume this conversation", agent.Name)
		}
		return exec.Command(agent.Binary, slices.Concat(agent.Tell, agent.Resume(s.ID))...), nil
	}
	if agent.Skill != nil {
		prompt = agent.Skill(skill, prompt)
	}
	args := agent.Args(prompt)
	if s.ID != "" && agent.NewSession != nil {
		args = append(agent.NewSession(s.ID), args...)
	}
	return exec.Command(agent.Binary, slices.Concat(agent.Tell, args)...), nil
}
