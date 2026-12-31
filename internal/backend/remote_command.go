package backend

import "strings"

// AppendRemoteCommand appends a remote command to an SSH-style argument
// list. Several CLIs (coder ssh, gh codespace ssh) concatenate everything
// after the command separator and pass it to a remote shell, so a
// "sh -c 'script'" invocation must be collapsed to just "script" to avoid
// double-shell wrapping. With positional arguments, preserve the inner
// shell and quote each word for the outer one.
//
// An empty command leaves args unchanged.
func AppendRemoteCommand(args, command []string) []string {
	if len(command) == 0 {
		return args
	}
	if len(command) >= 3 && command[0] == "sh" && command[1] == "-c" {
		if len(command) == 3 {
			return append(args, command[2])
		}
		var script strings.Builder
		script.WriteString("sh -c")
		for _, word := range command[2:] {
			script.WriteByte(' ')
			script.WriteString(ShellQuote(word))
		}
		return append(args, script.String())
	}
	return append(args, command...)
}
