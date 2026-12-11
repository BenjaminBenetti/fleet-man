package deps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/platform"
)

func TestEveryInstallableToolHasAnAITask(t *testing.T) {
	for _, d := range append(definitions(), clipboardFor(platform.DisplayUnknown)...) {
		if d.ID == IDWindowsClipboard {
			continue
		}
		if !CanAIInstall(d.ID) {
			t.Errorf("%s has no AI task", d.ID)
		}
	}
}

func TestAIPromptSaysWhatAndWhere(t *testing.T) {
	d, _ := lookup(IDDocker)
	prompt := AIPrompt(d, "Ubuntu 24.04.3 LTS on amd64, which installs packages with apt-get")
	for _, want := range []string{"Install docker", "Ubuntu 24.04.3 LTS on amd64", "docker group", "`docker info`", d.InstallURL, "sudo"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	d, _ = lookup(IDDevcontainer)
	if prompt := AIPrompt(d, "macOS 26.1 on arm64, with Homebrew"); !strings.Contains(prompt, minNode) || !strings.Contains(prompt, "@devcontainers/cli") {
		t.Errorf("devcontainer prompt:\n%s", prompt)
	}
}

func TestClaudePathLooksWhereTheInstallerPutsIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if got, ok := ClaudePath(); ok && !strings.HasPrefix(got, "/opt/homebrew/") && !strings.HasPrefix(got, "/usr/local/") {
		t.Fatalf("found Claude Code at %s in an empty home", got)
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, ok := ClaudePath(); !ok || got != filepath.Join(bin, "claude") {
		t.Errorf("ClaudePath() = %q, %v", got, ok)
	}
}

func TestAIInstallStartsClaudeWithThePromptInATerminal(t *testing.T) {
	dir := fakeBin(t, "claude")
	var argv []string
	old := openTerminal
	openTerminal = func(a []string) error { argv = a; return nil }
	t.Cleanup(func() { openTerminal = old })
	if err := AIInstall(IDTmux); err != nil {
		t.Fatal(err)
	}
	if len(argv) != 5 || argv[0] != "/bin/sh" || argv[3] != filepath.Join(dir, "claude") {
		t.Fatalf("argv %q", argv)
	}
	prompt, err := os.ReadFile(argv[4])
	if err != nil || !strings.Contains(string(prompt), "Install tmux") {
		t.Fatalf("prompt file: %q %v", prompt, err)
	}

	// The shell reads the prompt, removes its file and hands it to Claude
	// Code as one argument.
	fake := filepath.Join(t.TempDir(), "claude")
	got := filepath.Join(t.TempDir(), "argv")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$#\" \"$1\" > "+got+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := exec.Command(argv[0], argv[1], argv[2], fake, argv[4])
	run.Env = append(os.Environ(), "PATH=/usr/bin:/bin")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	seen, _ := os.ReadFile(got)
	if !strings.HasPrefix(string(seen), "1\nInstall tmux") {
		t.Errorf("claude got %q", seen)
	}
	if _, err := os.Stat(argv[4]); !os.IsNotExist(err) {
		t.Errorf("the prompt file stayed: %v", err)
	}
}

func TestAIInstallNeedsClaude(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fakeBin(t)
	if err := AIInstall(IDTmux); err == nil || !strings.Contains(err.Error(), "Claude Code isn't installed") {
		t.Errorf("AIInstall: %v", err)
	}
}
