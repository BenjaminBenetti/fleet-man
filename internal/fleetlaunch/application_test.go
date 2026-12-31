package fleetlaunch

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRootApplicationRefusesUserBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux instance")
	}
	file := filepath.Join(t.TempDir(), "fleet")
	if err := os.WriteFile(file, []byte("#!/bin/sh\necho ran\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv := RootApplicationArgv()
	argv[2] = strings.ReplaceAll(argv[2], RemotePath, file)
	if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err == nil || strings.Contains(string(out), "ran") {
		t.Fatalf("ran a user binary as the root helper: %q, %v", out, err)
	}
}
