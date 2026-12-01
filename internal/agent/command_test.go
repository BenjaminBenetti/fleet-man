package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCommandWithSkill(t *testing.T) {
	for _, tc := range []struct{ binary, want string }{
		{"claude", "/captain make it so"},
		{"codex", "make it so"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, tc.binary), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		cmd, err := CommandWithSkill("captain", "make it so")
		if err != nil {
			t.Fatal(err)
		}
		if len(cmd.Args) != 2 || cmd.Args[1] != tc.want {
			t.Errorf("%s: %q, want the prompt %q", tc.binary, cmd.Args, tc.want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := CommandWithSkill("captain", "x"); err == nil {
		t.Error("no agent is installed, yet there is a command")
	}
}
