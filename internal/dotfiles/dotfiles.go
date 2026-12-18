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
	// user detaches from tmux, killing SSHFS mounts. runInstallScript keeps
	// Fleet's other installs out of its way for as long as it runs.
	return fmt.Sprintf(
		`if [ ! -d ~/dotfiles ]; then echo '==> Cloning dotfiles...'; GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new' git clone %s ~/dotfiles && (cd ~/dotfiles && setsid sh -c %s sh %s); fi; `,
		ShQuote(repo), ShQuote(runInstallScript), ShQuote(script),
	)
}
