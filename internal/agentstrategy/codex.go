package agentstrategy

import (
	"encoding/json"
	"path"

	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/mcpbridge"
	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

type codexStrategy struct{}

func (codexStrategy) Tool() state.AgentTool  { return state.AgentToolCodex }
func (codexStrategy) SupportsFleetMCP() bool { return true }

func (codexStrategy) FleetMCP(p FleetMCPParams) (Setup, bool) {
	if p.Dir == "" || len(p.Bridge) == 0 {
		return Setup{}, false
	}
	// JSON string and string-array literals are valid TOML values. Pass the
	// whole inline table as one -c argument when the instance shell runs Codex.
	command, _ := json.Marshal(p.Bridge[0])
	args, _ := json.Marshal(append([]string{}, p.Bridge[1:]...))
	config := "mcp_servers.fleet={command=" + string(command) + ",args=" + string(args) + "}"
	skill := path.Join(p.Dir, "codex", admiralskill.Name)
	bin := path.Join(p.Dir, "codex", "bin")
	launcher := "#!/bin/sh\nif [ -S " + shellquote.Single(mcpbridge.ContainerSocketPath) + " ]; then\n" +
		"  exec \"$FLEET_CODEX_EXECUTABLE\" -c " + shellquote.Single(config) + " \"$@\"\nfi\n" +
		"exec \"$FLEET_CODEX_EXECUTABLE\" \"$@\"\n"
	return Setup{
		Files: []File{
			{Path: path.Join(skill, "SKILL.md"), Content: admiralskill.Content(), Mode: 0644},
			{Path: path.Join(bin, "codex"), Content: []byte(launcher), Mode: 0755},
		},
		Env: []EnvVar{{Name: "FLEET_CODEX_BIN", Value: bin}},
	}, true
}
