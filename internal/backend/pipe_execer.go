package backend

// PipeExecer builds a quiet command on a byte-clean channel for backends
// whose ordinary exec command requests a terminal even with piped stdin.
// For example, Codespaces uses ssh -T for a binary stream, keeping ssh -t
// for interactive commands.
type PipeExecer interface {
	PipeExecCommand(workspaceDir string, command []string) *Cmd
}

// TerminalExecer requests a remote terminal for an interactive command
// when attaching a PTY to the local process alone is not enough.
type TerminalExecer interface {
	TerminalExecCommand(workspaceDir string, command []string) *Cmd
}
