package fleetlaunch

import (
	"fmt"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

// ConfigureCodex installs Fleet's instance-local system hooks and footer
// registration. The staged binary and its paths are the same for every user.
func ConfigureCodex(b backend.Backend, workspace string) error {
	script := `if [ "$(id -u)" = 0 ] || [ -w /etc/codex ]; then exec /usr/bin/fleet codex-setup; fi
if command -v sudo >/dev/null && sudo -n -l /usr/bin/fleet codex-setup >/dev/null 2>&1; then
  exec sudo -n /usr/bin/fleet codex-setup
fi
exec /usr/bin/fleet codex-setup --user-hooks`
	if out, err := b.ExecCommand(workspace, []string{"sh", "-c", script}).CombinedOutputWithTimeout(backend.CopyTimeout); err != nil {
		return fmt.Errorf("install Codex integration: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
