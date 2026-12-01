package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// CheckTypes runs the TypeScript compiler over a plugin and writes what it
// finds to out; false is that it found something. The compiler and the types of
// the shared packages are installed into the SDK, with npm, the first time.
func CheckTypes(ctx context.Context, p Plugin, out io.Writer) (bool, error) {
	tsc := filepath.Join(SDKDir(), "node_modules", "typescript", "bin", "tsc")
	if _, err := os.Stat(tsc); err != nil {
		if _, err := exec.LookPath("npm"); err != nil {
			return false, errors.New("checking types needs npm")
		}
		fmt.Fprintln(out, "installing the TypeScript compiler…")
		npm := exec.CommandContext(ctx, "npm", "install", "--no-audit", "--no-fund", "--ignore-scripts", "--loglevel=error")
		npm.Dir = SDKDir()
		npm.Stdout, npm.Stderr = io.Discard, out
		if err := npm.Run(); err != nil {
			return false, fmt.Errorf("npm install in %s: %w", npm.Dir, err)
		}
	}
	dir, err := filepath.EvalSymlinks(p.Dir)
	if err != nil {
		return false, err
	}
	// The plugin's own tsconfig.json is for an editor, and it need not have one.
	conf, err := json.Marshal(map[string]any{
		"extends": filepath.Join(SDKDir(), "tsconfig.json"),
		"files":   []string{filepath.Join(SDKDir(), "plugin.d.ts")},
		"include": []string{filepath.Join(dir, "**", "*")},
		"exclude": []string{filepath.Join(dir, "node_modules")},
	})
	if err != nil {
		return false, err
	}
	path := filepath.Join(SDKDir(), "tsconfig."+p.ID+".json")
	if err := os.WriteFile(path, conf, 0o644); err != nil {
		return false, err
	}
	defer os.Remove(path)
	cmd := exec.CommandContext(ctx, "node", tsc, "-p", path, "--pretty", "false")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return err == nil, err
}
