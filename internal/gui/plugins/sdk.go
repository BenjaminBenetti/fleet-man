package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/admiralskill"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
)

// GuideName is the guide to writing a plugin, in the SDK folder.
const GuideName = "GUIDE.md"

// SDKDir is what there is to write plugins by: the guide, the GUI's own source,
// the daemon's protobuf contract and the list of what can be imported. It is in
// the plugins folder so that an agent working there has it in reach.
func SDKDir() string { return filepath.Join(Dir(), ".sdk") }

// InstallSDK writes the SDK that goes with the GUI app in appDir, unless that
// very one is there.
func InstallSDK(appDir string) error {
	files := map[string][]byte{
		GuideName: admiralskill.PluginGuide(),
		"VERSION": []byte(version.Version + "\n"),
	}
	for name, body := range fleetgrpc.ProtoFiles() {
		files["proto/"+name] = body
	}
	root := filepath.Join(appDir, "sdk")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		return fmt.Errorf("the GUI in %s has no SDK: %w", appDir, err)
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%s %d\n", n, len(files[n]))
		h.Write(files[n])
	}
	sum := hex.EncodeToString(h.Sum(nil))
	stamp := filepath.Join(SDKDir(), ".sum")
	if got, err := os.ReadFile(stamp); err == nil && string(got) == sum {
		return nil
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(Dir(), ".sdk-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	files[".sum"] = []byte(sum)
	for n, body := range files {
		path := filepath.Join(tmp, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	// What was installed there to typecheck with stays.
	_ = os.Rename(filepath.Join(SDKDir(), "node_modules"), filepath.Join(tmp, "node_modules"))
	if err := os.RemoveAll(SDKDir()); err != nil {
		return err
	}
	return os.Rename(tmp, SDKDir())
}

// LoadExports reads what plugins may import, from the installed SDK. Without
// one there is nothing to check names against, and the result is nil.
func LoadExports() (Exports, error) {
	raw, err := os.ReadFile(filepath.Join(SDKDir(), "exports.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out Exports
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(SDKDir(), "exports.json"), err)
	}
	return out, nil
}
