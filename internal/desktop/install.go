package desktop

import (
	"errors"
	"fmt"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/dotfiles"
)

// InstallScript prepares a single environment. Run it with sh -c as the
// session user (or with the backend root class when p.UseRoot). It never
// starts a desktop: graphical processes must belong to the session user.
func InstallScript(id string, p Probe) (string, error) {
	spec, ok := lookupEnvironment(id)
	if !ok {
		return "", errors.New("unknown desktop environment")
	}
	for _, e := range p.Environments {
		if e.ID != id {
			continue
		}
		if e.UnavailableReason != "" {
			return "", errors.New(e.UnavailableReason)
		}
		if e.Installed {
			return ":", nil
		}
		packages := p.distro.packages(id)
		transaction := installTransactions[p.distro.manager]
		if packages == "" || transaction == "" {
			return "", fmt.Errorf("%s has no installer for this instance", spec.name)
		}
		hint := "Check the package manager output and the image's enabled repositories."
		if p.distro.family == "rhel" {
			hint = "Check the package manager output. RHEL-based images usually need EPEL and CRB repositories for desktop packages."
		}
		// Only built-in, allowlisted values. Never splice a user-supplied
		// session name, OS release string or path into a command.
		return dotfiles.SetupLockScript() + fmt.Sprintf(installTemplate,
			spec.readyCheck(p.distro.gnomeMode()), spec.name, packages, transaction, hint), nil
	}
	return "", errors.New("desktop environment was not probed")
}

// readyCheck is the shell equivalent of hasCommands. Recheck under the lock
// in case another install completed while we waited.
func (e environmentSpec) readyCheck(mode gnomeMode) string {
	var paths []string
	for _, profile := range e.commands(mode) {
		var commands []string
		for _, word := range strings.Fields(profile) {
			commands = append(commands, "have "+strings.ReplaceAll(word, "|", " "))
		}
		paths = append(paths, "{ "+strings.Join(commands, " && ")+"; }")
	}
	return strings.Join(paths, " || ")
}

// The daemon serializes desktop installs per instance even where there is no
// flock. Also take Fleet's in-instance setup lock to wait for dotfiles/tmux.
// Keep the descriptor out of package scripts and any children they spawn.
const installTemplate = `
have() {
    for cmd in "$@"; do
        command -v "$cmd" >/dev/null 2>&1 && return 0
    done
    missing="$missing $*"
    return 1
}
ready() { %[1]s; }
fleet_lock 1800 false
if [ "$?" = 1 ]; then
    echo "Another installation is still in progress. Retry after it finishes." >&2
    exit 1
fi
if ready; then exit 0; fi

if [ "$(id -u)" = 0 ]; then
    as_root() { "$@" 9>&- </dev/null; }
elif have sudo && sudo -n true </dev/null >/dev/null 2>&1; then
    as_root() { sudo -n "$@" 9>&- </dev/null; }
elif have doas && doas -n true </dev/null >/dev/null 2>&1; then
    as_root() { doas -n "$@" 9>&- </dev/null; }
else
    echo "Installing %[2]s needs root, passwordless sudo or doas. Use an image with the packages preinstalled." >&2
    exit 1
fi

echo "==> Installing %[2]s and its display server"
set -- %[3]s
%[4]s
if [ "$?" != 0 ]; then
    echo "Could not install %[2]s. %[5]s" >&2
    exit 1
fi
echo "==> Checking %[2]s"
missing=
if ! ready; then
    echo "Commands still missing after installing %[2]s:$missing. Check the image and executable search path." >&2
    exit 1
fi
`

// Use the configured repositories only. Desktop meta-packages and optional
// dependencies frequently bring in login services unrelated to the session.
// A stale third-party repo need not prevent an apt install from cached lists.
var installTransactions = map[string]string{
	"apt-get": `desktop_apt() {
    as_root env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=600 -o Acquire::Retries=2 "$@"
}
echo "==> Refreshing package lists"
desktop_apt -qq update || echo "==> Using the available package lists"
echo "==> Resolving packages"
desktop_apt install -y --no-install-recommends --no-remove --no-upgrade "$@"`,
	"dnf":      `as_root dnf -y --setopt=install_weak_deps=False install "$@"`,
	"microdnf": `as_root microdnf -y --setopt=install_weak_deps=0 install "$@"`,
	"apk":      `as_root apk add --no-cache "$@"`,
	"zypper":   `as_root zypper --non-interactive install --no-recommends "$@"`,
	// A fresh Arch image contains no database. Avoid partial upgrades or
	// doing a full system upgrade just to launch a desktop. Ask pacman
	// whether the transaction would replace any installed packages.
	"pacman": `if [ ! -f /var/lib/pacman/sync/extra.db ]; then
    echo "==> Refreshing package lists"
    as_root pacman --noconfirm -Sy || exit 1
fi
echo "==> Resolving packages"
planned=$(pacman --noconfirm --needed -Sp --print-format '%n' "$@") || exit 1
if [ -n "$planned" ]; then
    set -f
    upgrades=$(pacman -Qq -- $planned 2>/dev/null)
    if [ -n "$upgrades" ]; then
        echo "These desktop packages require an Arch system upgrade. Update the instance and retry." >&2
        exit 1
    fi
fi
as_root pacman --noconfirm --needed -S "$@"`,
}
