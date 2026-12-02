package create

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	mountresolver "github.com/BenjaminBenetti/fleet-man/internal/mounts/resolver"
)

// Execute the actual home/login provisioning script in an isolated directory.
type localMountBackend struct{ backend.Backend }

func (localMountBackend) ExecCommand(workspace string, command []string) *backend.Cmd {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = workspace
	return backend.NewCmd(cmd, nil)
}

func TestSharedLoginLinkSurvivesProvision(t *testing.T) {
	shared := filepath.Join(t.TempDir(), ".claude.json")
	if err := os.WriteFile(shared, nil, 0600); err != nil {
		t.Fatal(err)
	}
	first, second := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(first, ".claude.json"), []byte(`{"fixture":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []string{first, second, first} {
		link := mountresolver.Symlink{Source: shared, Target: filepath.Join(ws, ".claude.json"), SeedContent: "{}"}
		if err := applyMountSymlinks(localMountBackend{}, ws, []mountresolver.Symlink{link}); err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(link.Target); err != nil || got != shared {
			t.Fatalf("login link %q: %v", got, err)
		}
		if got, err := os.ReadFile(link.Target); err != nil || string(got) != `{"fixture":1}` {
			t.Fatalf("login changed: %v", err)
		}
	}
}
