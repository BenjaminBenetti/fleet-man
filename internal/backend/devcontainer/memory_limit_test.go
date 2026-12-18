package devcontainer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// writeDevcontainerJSON writes a .devcontainer/devcontainer.json under a new
// workspace folder and returns the folder and the file's path.
func writeDevcontainerJSON(t *testing.T, content string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".devcontainer", "devcontainer.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return dir, configPath
}

// runArgsOf reads the runArgs of the devcontainer.json at path.
func runArgsOf(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		RunArgs []string `json:"runArgs"`
	}
	if err := json.Unmarshal(toStrictJSON(raw), &config); err != nil {
		t.Fatalf("rewritten config does not parse: %v", err)
	}
	return config.RunArgs
}

// TestApplyMemoryLimitAddsCapAndRestores checks that the cap is in the config
// while `devcontainer up` would run — RAM and swap, both — that the repo's own
// runArgs are kept, and that restore puts back the file byte for byte,
// comments included, since the workspace is a checkout the user commits from.
func TestApplyMemoryLimitAddsCapAndRestores(t *testing.T) {
	original := `{
  // the repo's own run options
  "image": "mcr.microsoft.com/devcontainers/base:ubuntu",
  "runArgs": ["--privileged",],
}`
	dir, configPath := writeDevcontainerJSON(t, original)

	restore, applied, err := applyMemoryLimit(dir, 12)
	if err != nil || !applied {
		t.Fatalf("applyMemoryLimit = applied %v, err %v; want applied, nil", applied, err)
	}
	got := runArgsOf(t, configPath)
	want := []string{"--privileged", "--memory=12288m", "--memory-swap=12288m"}
	if !slices.Equal(got, want) {
		t.Fatalf("runArgs during up = %q, want %q", got, want)
	}

	restore()
	after, _ := os.ReadFile(configPath)
	if string(after) != original {
		t.Fatalf("restore left %q, want the original bytes back", after)
	}
}

// TestApplyMemoryLimitKeepsRepoMemory checks that a repo which caps its own
// container keeps its cap in every docker spelling: the repo knows what its
// container needs, and two --memory flags would leave docker to pick one.
func TestApplyMemoryLimitKeepsRepoMemory(t *testing.T) {
	for _, own := range []string{`"--memory=4g"`, `"--memory", "4g"`, `"-m", "4g"`, `"-m4g"`} {
		original := `{"image": "x", "runArgs": [` + own + `]}`
		dir, configPath := writeDevcontainerJSON(t, original)

		restore, applied, err := applyMemoryLimit(dir, 12)
		if err != nil || !applied {
			t.Fatalf("%s: applyMemoryLimit = applied %v, err %v; want applied, nil", own, applied, err)
		}
		after, _ := os.ReadFile(configPath)
		if string(after) != original {
			t.Fatalf("%s: config rewritten to %q; a repo's own --memory must stand", own, after)
		}
		restore()
	}
}

// TestApplyMemoryLimitNoLimitIsNoop checks that a fleet with no limit never
// touches the file, so fleets that do not use the setting see no change.
func TestApplyMemoryLimitNoLimitIsNoop(t *testing.T) {
	original := `{"image": "x"}`
	dir, configPath := writeDevcontainerJSON(t, original)

	restore, applied, err := applyMemoryLimit(dir, 0)
	if err != nil || !applied {
		t.Fatalf("applyMemoryLimit(0) = applied %v, err %v; want applied (nothing to do), nil", applied, err)
	}
	restore()
	after, _ := os.ReadFile(configPath)
	if string(after) != original {
		t.Fatalf("config changed to %q with no limit set", after)
	}
}

// TestApplyMemoryLimitUnparsableFallsBack checks that a config fleet cannot
// read reports the cap as not applied, so up caps the running container
// instead — the instance must never come up silently uncapped.
func TestApplyMemoryLimitUnparsableFallsBack(t *testing.T) {
	original := `{"image": "x", "runArgs": "--privileged"}`
	dir, configPath := writeDevcontainerJSON(t, original)

	restore, applied, err := applyMemoryLimit(dir, 8)
	if err != nil || applied {
		t.Fatalf("applyMemoryLimit on runArgs that is not a list = applied %v, err %v; want not applied, nil", applied, err)
	}
	restore()
	after, _ := os.ReadFile(configPath)
	if string(after) != original {
		t.Fatalf("config changed to %q though it could not be read", after)
	}
}

// TestApplyMemoryLimitMissingConfigFallsBack checks that a workspace with no
// devcontainer.json also falls back to capping the container after up.
func TestApplyMemoryLimitMissingConfigFallsBack(t *testing.T) {
	restore, applied, err := applyMemoryLimit(t.TempDir(), 8)
	if err != nil || applied {
		t.Fatalf("applyMemoryLimit without a config = applied %v, err %v; want not applied, nil", applied, err)
	}
	restore()
}

// TestCloneRunArgsKeepSourceMemory checks that a clone gets its source's cap:
// a clone that dropped it could take the host's memory its source cannot.
func TestCloneRunArgsKeepSourceMemory(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	var inspected inspectedContainer
	inspected.HostConfig.Memory = 12 << 30
	inspected.HostConfig.MemorySwap = 12 << 30

	args, err := buildCloneRunArgs("fleet-clone-x:latest", t.TempDir(), "/workspaces/x", &inspected, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--memory", "12884901888", "--memory-swap", "12884901888"}
	if i := slices.Index(args, "--memory"); i < 0 || !slices.Equal(args[i:i+4], want) {
		t.Fatalf("clone run args = %q, want them to carry %q", args, want)
	}
}
