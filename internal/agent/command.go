package agent

import "os/exec"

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

// CommandWithSkill is CommandWithPrompt with one of the agent's installed
// skills loaded ahead of the prompt. An agent that fleet installs no skills for
// gets the prompt as it is.
func CommandWithSkill(skill, prompt string) (*exec.Cmd, error) {
	agent, err := findAgentEntry()
	if err != nil {
		return nil, err
	}
	if agent.Skill != nil {
		prompt = agent.Skill(skill, prompt)
	}
	return exec.Command(agent.Binary, agent.Args(prompt)...), nil
}
