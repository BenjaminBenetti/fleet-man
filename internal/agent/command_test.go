package agent

import (
	"os"
	"path/filepath"
	"slices"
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
		cmd, err := CommandWithSkill("captain", "make it so", Session{})
		if err != nil {
			t.Fatal(err)
		}
		if len(cmd.Args) != 2 || cmd.Args[1] != tc.want {
			t.Errorf("%s: %q, want the prompt %q", tc.binary, cmd.Args, tc.want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := CommandWithSkill("captain", "x", Session{}); err == nil {
		t.Error("no agent is installed, yet there is a command")
	}
}

func TestCommandInSession(t *testing.T) {
	const id = "641dd9f8-f20e-45b8-8dcd-d8975f396512"
	for _, tc := range []struct {
		binary string
		s      Session
		want   []string // nil for an error
	}{
		{"claude", Session{ID: id}, []string{"--session-id", id, "/captain go"}},
		{"claude", Session{ID: id, Resume: true}, []string{"--resume", id}},
		{"claude", Session{Resume: true}, nil},
		{"codex", Session{ID: id}, []string{"go"}},
		{"codex", Session{ID: id, Resume: true}, nil},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, tc.binary), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		cmd, err := CommandWithSkill("captain", "go", tc.s)
		if tc.want == nil {
			if err == nil {
				t.Errorf("%s %+v: %q, want an error", tc.binary, tc.s, cmd.Args)
			}
			continue
		}
		if err != nil || !slices.Equal(cmd.Args[1:], tc.want) {
			t.Errorf("%s %+v: %v, %v, want %q", tc.binary, tc.s, cmd, err, tc.want)
		}
	}
}
