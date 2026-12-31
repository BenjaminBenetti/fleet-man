package backend

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRemoteScriptWithArguments(t *testing.T) {
	// Coder and OpenSSH join the command with spaces before the remote
	// shell runs it. The home installer and its cleanup use $1, $2, ...
	args := []string{"sh", "-c", "set -e\nprintf '%s\\n' \"$0\" \"$1\" \"$2\" \"$3\"", "sh", "/tmp/user's path", "$HOME", ""}
	command := strings.Join(AppendRemoteCommand(nil, args), " ")
	cmd := exec.Command("sh", "-c", command)
	cmd.Env = []string{"HOME=/tmp"}
	out, err := cmd.Output()
	if err != nil || string(out) != "sh\n/tmp/user's path\n$HOME\n\n" {
		t.Fatalf("lost script arguments in the remote shell (exit error %v)", err)
	}
}
