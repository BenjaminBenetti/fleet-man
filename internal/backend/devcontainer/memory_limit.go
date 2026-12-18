package devcontainer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
)

// applyMemoryLimit gives the container `devcontainer up` is about to make the
// fleet's memory cap, by adding --memory and --memory-swap (equal, so the cap
// holds swap too) to the runArgs of the workspace's devcontainer.json for the
// length of the up. The CLI has no flag of its own for run options, and the
// cap must be on the container from its first process: the repo's
// postCreateCommand runs inside up, before anything after it could act.
// Swap is capped with it because a container allowed to swap pages against
// the host's swap file and stalls the host just the same before the OOM
// killer acts.
//
// The file is rewritten the way neutralizeConflictingMounts rewrites it, and
// the returned restore puts back the bytes it found; call it after the
// mounts' restore has been deferred, so the two restores run in reverse
// order and the file ends exactly as it started.
//
// applied reports whether the cap is now in the config. It is true, with a
// no-op restore, when there is nothing to do: no limit, or a repo whose
// runArgs already set --memory, whose own cap wins. It is false when the
// file is missing or cannot be parsed; the caller then caps the container
// once it exists (capContainerMemory) rather than leaving it uncapped.
func applyMemoryLimit(workspaceDir string, gb float64) (restore func(), applied bool, err error) {
	noop := func() {}
	size := fleet.InstanceMemoryDockerSize(gb)
	if size == "" {
		return noop, true, nil
	}

	configPath, original, err := findDevcontainerJSON(workspaceDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return noop, false, nil
		}
		return noop, false, err
	}

	rewritten, changed, err := addMemoryRunArgs(original, size)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fleet: could not parse %s to add the memory limit (capping the container after it starts): %v\n", configPath, err)
		return noop, false, nil
	}
	if !changed {
		fmt.Fprintf(os.Stderr, "fleet: %s sets its own --memory; keeping it over the fleet's %s limit\n", configPath, size)
		return noop, true, nil
	}

	if err := os.WriteFile(configPath, rewritten, 0644); err != nil {
		return noop, false, fmt.Errorf("rewriting %s: %w", configPath, err)
	}
	return func() { _ = os.WriteFile(configPath, original, 0644) }, true, nil
}

// addMemoryRunArgs appends --memory=<size> and --memory-swap=<size> to the
// config's runArgs. changed is false, with the original bytes, when runArgs
// already sets a memory limit in any of docker's spellings (--memory,
// --memory=…, -m, -m…). Like stripConflictingMounts it drops comments and
// formatting, which the caller's restore puts back.
func addMemoryRunArgs(original []byte, size string) (rewritten []byte, changed bool, err error) {
	var config map[string]any
	if err := json.Unmarshal(toStrictJSON(original), &config); err != nil {
		return nil, false, err
	}
	var runArgs []any
	if raw, ok := config["runArgs"]; ok {
		if runArgs, ok = raw.([]any); !ok {
			return nil, false, fmt.Errorf("runArgs is %T, not a list", raw)
		}
	}
	for _, arg := range runArgs {
		if s, ok := arg.(string); ok && setsMemory(s) {
			return original, false, nil
		}
	}
	config["runArgs"] = append(runArgs, "--memory="+size, "--memory-swap="+size)
	rewritten, err = json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return rewritten, true, nil
}

// setsMemory reports whether one docker run argument sets the memory limit.
// --memory-swap and --memory-reservation do not: they only shape a limit.
func setsMemory(arg string) bool {
	if arg == "--memory" || strings.HasPrefix(arg, "--memory=") {
		return true
	}
	return strings.HasPrefix(arg, "-m") && !strings.HasPrefix(arg, "--")
}

// capContainerMemory sets the fleet's memory cap on a container that exists,
// for when applyMemoryLimit could not put it in the config. It is the weaker
// path, since the container's setup has already run uncapped, which is why
// it is the fallback and not the rule.
func capContainerMemory(containerID string, gb float64) error {
	size := fleet.InstanceMemoryDockerSize(gb)
	if size == "" || containerID == "" {
		return nil
	}
	out, err := exec.Command("docker", "update", "--memory", size, "--memory-swap", size, containerID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker update --memory %s: %w: %s", size, err, strings.TrimSpace(string(out)))
	}
	return nil
}
