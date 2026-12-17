package dotfiles

import (
	"fmt"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"

	"github.com/BenjaminBenetti/fleet-man/internal/state"
)

// ShQuote returns value wrapped in single quotes, safe for a /bin/sh literal.
// Thin delegate kept for the established name; the one implementation lives in
// internal/shellquote.
func ShQuote(value string) string {
	return shellquote.Single(value)
}

// TmuxEnsureInstalled is a shell snippet that installs tmux if it is not
// already present. Shared by the CLI's spawn-session/exec-in-session commands
// and the TUI's session-creation paths so containers without tmux preinstalled
// get it on first use.
//
// `apt-get update` and `apt-get install` are joined with `;` (not `&&`) inside
// a brace group: some images have stale or misconfigured apt repos where
// `update` exits non-zero (e.g. a GPG warning on a third-party repo), which
// would otherwise short-circuit the install. The group's exit code is the
// install's, so the fallback chain still works correctly.
//
// Another installer (a dotfiles script, say) may hold apt's locks in a new
// instance, so apt waits for them: see aptInstallTmux. When every method
// fails, the end of apt's errors follows the ERROR line. Their file is named
// by pid, so concurrent installs and other users' do not share it.
//
// One line, free of unquoted expansions that need word splitting: the coder
// and codespaces backends hand it to the user's login shell, maybe zsh.
var TmuxEnsureInstalled = `command -v tmux >/dev/null 2>&1 || { echo '==> Installing tmux...'; fleet_waits=0; ` +
	aptInstallTmux("") + ` 2>` + tmuxInstallErrors + ` || ` +
	aptInstallTmux("sudo ") + ` 2>>` + tmuxInstallErrors + ` || ` +
	`(apk add tmux) 2>/dev/null || (sudo apk add tmux) 2>/dev/null || (dnf install -y tmux) 2>/dev/null || (sudo dnf install -y tmux) 2>/dev/null || ` +
	`{ echo 'ERROR: failed to install tmux'; tail -n 10 ` + tmuxInstallErrors + ` 2>/dev/null; }; rm -f ` + tmuxInstallErrors + `; }; `

const tmuxInstallErrors = `"/tmp/fleet-tmux-install.$$.err"`

// aptInstallTmux is the brace group that installs tmux with apt-get, run
// through prefix ("" or "sudo ").
//
// DPkg::Lock::Timeout (apt 1.9.11; older apt ignores it) makes the install
// wait up to 5 minutes for dpkg's lock. It does not cover the package lists'
// lock, on which `update` fails at once, so update is run again every 5s while
// that lock is held, for up to 5 minutes over both attempts (fleet_waits).
func aptInstallTmux(prefix string) string {
	apt := prefix + `apt-get -o DPkg::Lock::Timeout=300 `
	return `{ while fleet_err=$(LC_ALL=C ` + apt + `update -qq 2>&1 >/dev/null); ` +
		`case "$fleet_err" in *'Could not get lock'*) [ "$fleet_waits" -lt 60 ];; *) false;; esac; ` +
		`do fleet_waits=$((fleet_waits+1)); sleep 5; done; ` +
		`[ -z "$fleet_err" ] || printf '%s\n' "$fleet_err" >&2; ` +
		apt + `install -y -qq tmux; }`
}

// SetupScript returns the raw shell snippet for dotfiles installation
// regardless of the auto-install setting. Returns empty if dotfiles are not
// configured (repo URL or install script missing).
func SetupScript(config *state.Config) string {
	if config == nil {
		return ""
	}
	repo := config.DotfilesSettings.RepoURL
	script := config.DotfilesSettings.InstallScript
	if repo == "" || script == "" {
		return ""
	}
	// Run the install script under setsid so that any long-lived
	// processes it spawns (e.g. sshfs's ssh subprocess) are placed in a
	// new session/process group.  Without this, those children inherit
	// the docker-exec pty's process group and receive SIGHUP when the
	// user detaches from tmux, killing SSHFS mounts.
	return fmt.Sprintf(
		`if [ ! -d ~/dotfiles ]; then echo '==> Cloning dotfiles...'; GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new' git clone %s ~/dotfiles && (cd ~/dotfiles && setsid sh %s); fi; `,
		ShQuote(repo), ShQuote(script),
	)
}
