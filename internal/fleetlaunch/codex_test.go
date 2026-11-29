package fleetlaunch

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCodexAdminPathChecksSymlinksAndParents(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the provisioning command runs inside Linux instances")
	}
	link := filepath.Join(t.TempDir(), "shell")
	if err := os.Symlink("/bin/sh", link); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"/bin/sh": true, link: false, link + ".missing": false} {
		out, err := exec.Command("sh", "-c", codexAdminPath+"\nadmin_path \"$1\"", "sh", path).CombinedOutput()
		if (err == nil) != want {
			t.Errorf("admin_path %s: %v (%s), want success=%t", path, err, out, want)
		}
	}
}
