package fleetlaunch

import (
	"errors"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

// RootApplicationArgv is used only after the session user was denied
// access to the engine. Do not inherit that user's kubeconfig, plugins or
// PATH, or run a user-writable fallback copy with elevated privileges.
func RootApplicationArgv() []string {
	return []string{"/bin/sh", "-c", `export PATH=/usr/bin:/bin
` + codexAdminPath + `
admin_path /usr/bin/fleet || exit 1
exec env -i HOME=/root PATH="$PATH" /usr/bin/fleet appview`}
}

// EnsureRootApplication is only for the Docker permission retry. Some
// images lack sudo and have only a home install. Use the normal verified
// staging path under /usr/bin, never the session user's file. Check the
// ownership chain even before EnsureFresh probes an existing binary.
func EnsureRootApplication(root backend.Backend, workspace string, repair bool) error {
	probe := codexAdminPath + `
admin_path /usr/bin || exit 1
if [ -e /usr/bin/fleet ] || [ -L /usr/bin/fleet ]; then
  admin_path /usr/bin/fleet || exit 1
  if [ -x /usr/bin/fleet ]; then echo ready; fi
fi`
	out, err := root.ExecCommandQuiet(workspace, []string{"sh", "-c", probe}).CombinedOutputWithTimeout(backend.CopyTimeout)
	if err != nil {
		return errors.New("cannot verify the system helper path")
	}
	if repair || strings.TrimSpace(string(out)) != "ready" {
		_, err = EnsureFresh(root, workspace, nil)
	}
	return err
}
