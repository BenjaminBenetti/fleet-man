package fleetlaunch

import (
	"fmt"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
)

// Managed Codex hooks run without user review. Check the installer and its
// configuration, including each symlink's target and parent directories,
// before running the installer as root.
const codexAdminPath = `admin_path() (
  [ -e "$1" ] || return 1
  parent=${1%/*}
  if [ "$1" != / ]; then admin_path "${parent:-/}" || return 1; fi
  attrs=$(stat -c '%u %a' -- "$1") || return 1
  [ "${attrs%% *}" = 0 ] || return 1
  if [ -L "$1" ]; then
    target=$(readlink -- "$1") || return 1
    case "$target" in
      /*) admin_path "$target" ;;
      *) admin_path "$parent/$target" ;;
    esac
  else
    [ "$((0${attrs#* } & 022))" = 0 ]
  fi
)`

// ConfigureCodex installs instance-local hooks and the footer registration,
// falling back to reviewable hooks when the system layer is unavailable.
func ConfigureCodex(b backend.Backend, workspace string) error {
	script := `export PATH=/usr/bin:/bin
` + codexAdminPath + `
if admin_path /usr/bin/fleet; then
  system=true
  for path in /etc /etc/codex /etc/codex/hooks.json /etc/codex/config.toml /etc/codex/.fleet-codex.lock; do
    if [ -e "$path" ] || [ -L "$path" ]; then admin_path "$path" || system=false; fi
  done
  if "$system"; then
    if [ "$(id -u)" = 0 ]; then exec /usr/bin/fleet codex-setup; fi
    if command -v sudo >/dev/null && sudo -n -l /usr/bin/fleet codex-setup >/dev/null 2>&1; then
      exec sudo -n /usr/bin/fleet codex-setup
    fi
  fi
elif [ "$(id -u)" = 0 ]; then
  echo "Fleet executable must be administrator-owned for root provisioning" >&2
  exit 1
fi
exec /usr/bin/fleet codex-setup --user-hooks`
	if out, err := b.ExecCommand(workspace, []string{"sh", "-c", script}).CombinedOutputWithTimeout(backend.CopyTimeout); err != nil {
		return fmt.Errorf("install Codex integration: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
