package codespaces

import (
	"slices"
	"testing"
)

func TestExecChoosesTTYForNativeSSH(t *testing.T) {
	b := New()
	b.cacheName("work", "workspace")
	b.cacheSSHConfig("workspace", sshConfig{configPath: "ssh.config", host: "example"})
	stream := b.PipeExecCommand("work", []string{"cat"})
	terminal := b.ExecCommandQuiet("work", []string{"tmux"})
	if !slices.Contains(stream.Args, "-T") || slices.Contains(stream.Args, "-t") {
		t.Fatalf("piped ssh = %q", stream.Args)
	}
	if !slices.Contains(terminal.Args, "-t") || slices.Contains(terminal.Args, "-T") {
		t.Fatalf("terminal ssh = %q", terminal.Args)
	}
}
