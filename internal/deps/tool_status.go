package deps

import "os/exec"

// ToolStatus describes an optional tool, its install state, and purpose.
type ToolStatus struct {
	ID          string // the Dependency ID; empty for a tool fleet doesn't install
	Name        string
	Binary      string
	Description string
	InstallURL  string
	Found       bool
	// TerminalUI: only the terminal UI uses it; see Dependency.TerminalUI.
	TerminalUI bool
}

// CheckTools returns the install status of optional tools that unlock
// additional fleet-man capabilities.
func CheckTools() []ToolStatus {
	tools := []ToolStatus{
		{
			ID:          IDDevcontainer,
			Name:        "devcontainer",
			Binary:      "devcontainer",
			Description: "Adds local devcontainer development.",
			InstallURL:  "https://github.com/devcontainers/cli#npm-install",
		},
		{
			ID:          IDGH,
			Name:        "gh",
			Binary:      "gh",
			Description: "Adds remote codespace development.",
			InstallURL:  "https://cli.github.com",
		},
		{
			ID:          IDCoder,
			Name:        "coder",
			Binary:      "coder",
			Description: "Adds remote coder workspace development.",
			InstallURL:  "https://coder.com/docs/install",
		},
	}
	for _, d := range clipboardDeps() {
		tools = append(tools, ToolStatus{ID: d.ID, Name: d.Name, Binary: d.Binary, Description: d.Description, InstallURL: d.InstallURL, TerminalUI: true})
	}

	for i := range tools {
		_, err := exec.LookPath(tools[i].Binary)
		tools[i].Found = err == nil
	}

	return tools
}
