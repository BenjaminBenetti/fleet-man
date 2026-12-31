package dotfiles

import (
	"fmt"
	"strings"
	"time"
)

// Fleet serializes dotfiles, tmux and desktop installs using a file lock
// in the user's home. The dotfiles script may keep running after instance
// creation times out or the terminal closes. The script holds the lock
// itself so the kernel releases it when the script exits.
//
// Tmux and dotfiles wait at most setupLockWait and then go on without a lock. A
// script blocked on a prompt must not keep tmux out of the instance. Without
// flock(1) there is no lock, as before.

// setupLockWait is how many seconds an install waits for another one of
// Fleet's. It leaves the tmux install five minutes of its tmuxInstallWait for
// installs that are not Fleet's.
const setupLockWait = 240

// setupLock defines fleet_lock <seconds> <stop command>, which takes the lock
// on descriptor 9 of the shell. It returns 0 once the lock is held or the stop
// command succeeds, 1 when the time is up and 2 when there can be no lock.
// Whatever the shell runs next needs 9>&-: a daemon that inherited the
// descriptor would hold the lock for good.
var setupLock = oneLine(`
	fleet_lock() {
		command -v flock >/dev/null 2>&1 || return 2;
		{ mkdir -p "$HOME/.fleet" && ( : >>"$HOME/.fleet/setup.lock" ); } 2>/dev/null || return 2;
		exec 9>>"$HOME/.fleet/setup.lock";
		n=0;
		while :; do
			flock -n 9;
			case $? in 0) return 0;; 1) ;; *) return 2;; esac;
			[ "$n" -lt "$1" ] || return 1;
			[ "$n" -gt 0 ] || echo "==> Waiting for another install in this instance to finish...";
			n=$((n+1));
			sleep 1;
			! "$2" || return 0;
		done;
	};
`)

// SetupLockScript defines fleet_lock for installers running in the instance.
// Its arguments are the wait in seconds and a command that reports whether
// the install is no longer needed. It returns 0 on success, 1 on timeout,
// or 2 if locking is unavailable. Close descriptor 9 in child commands.
func SetupLockScript() string { return setupLock }

// installedMarker records, inside the clone, that its install script
// succeeded. It goes with the clone, so it never speaks for another one.
const installedMarker = ".git/fleet-installed"

// runInstallScript runs the install script "$1" in the current directory, the
// clone, under the lock. setup.done says when one last ended: the packages it
// installed are no sign of somebody else's install (see installTmux).
var runInstallScript = setupLock + oneLine(fmt.Sprintf(`
	fleet_lock %d false;
	sh "$1" 9>&-;
	rc=$?;
	{ touch "$HOME/.fleet/setup.done"; [ "$rc" -ne 0 ] || touch %s; } 2>/dev/null;
	exit "$rc";
`, setupLockWait, installedMarker))

// stillRunning is the exit code of a retry that found the attempt before it
// still running.
const stillRunning = 75

// RetryScript is script, a SetupScript, for another attempt after one that
// failed or ran out of time. Out of time is not stopped: the install script of
// that attempt may still be running in the instance, and clearing its clone or
// starting a second one beside it would break both. So the retry first waits
// for it, up to wait, and takes over its success. Only when it failed, or
// never got as far as the install script, is the clone cleared (a partial one
// would make script a no-op) and script run again.
func RetryScript(script string, wait time.Duration) string {
	check := setupLock + oneLine(fmt.Sprintf(`
		fleet_lock %d false;
		[ $? -ne 1 ] || { echo "the install script of an earlier attempt is still running"; exit %d; };
		[ ! -e "$HOME/dotfiles/%s" ] || exit 0;
		exit 1;
	`, int(wait.Seconds()), stillRunning, installedMarker))
	return `sh -c ` + ShQuote(check) + fmt.Sprintf(`; case $? in 0) exit 0;; %[1]d) exit %[1]d;; esac; rm -rf ~/dotfiles; `, stillRunning) + script
}

// oneLine joins the lines of a script, dropping indentation, blank lines and
// comment lines. Some launch paths retype their command or pass it through a
// terminal emulator, where a newline would end it early.
func oneLine(script string) string {
	var lines []string
	for _, line := range strings.Split(script, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, " ") + " "
}
