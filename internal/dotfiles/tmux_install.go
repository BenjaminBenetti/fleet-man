package dotfiles

import "fmt"

// TmuxEnsureInstalled is a shell snippet that installs tmux if it is not
// already present. Shared by the CLI's spawn-session/exec-in-session commands
// and the TUI's session-creation paths so containers without tmux preinstalled
// get it on first use.
//
// The install must not break another one in a new instance, nor be broken by
// it:
//
//   - Fleet's own, the dotfiles, is waited for through setupLock.
//   - Any other (an image's or project's setup script, the user) knows nothing
//     of Fleet, and its apt-get fails at once when apt's locks are taken. So
//     apt's lists and downloads for tmux are kept in a directory of their own,
//     which needs no lock and leaves the shared ones alone, and only the dpkg
//     run, seconds long, is done under dpkg's lock, once no other apt is at
//     work (idle, below). A script that pauses for longer than aptQuiet can
//     still start its next apt-get in those seconds: nothing outside it can
//     rule that out.
//
// When every method fails, the end of their errors follows the ERROR line.
//
// The work is done by an sh of its own, whatever the shell the snippet is
// given to: the coder and codespaces backends use the user's login shell,
// maybe zsh. It also keeps the lock's descriptor out of what follows the
// snippet, a tmux server among others.
var TmuxEnsureInstalled = `command -v tmux >/dev/null 2>&1 || sh -c ` + ShQuote(setupLock+installTmux) + `; `

const (
	// tmuxInstallWait is how many seconds after its start the install stops
	// waiting for others: Fleet's (setupLockWait at most), apt runs and dpkg's
	// lock. It ends, and says why it failed, before the ten minutes the desktop
	// GUI gives a launch (tmuxInstallTimeout in internal/gui/bridge).
	tmuxInstallWait = 540
	// aptQuiet is how many seconds without an apt run end the wait for a
	// script that ran one and goes on: it may be between two steps, or a shell
	// somebody left open. A run that ended less than that before the install
	// counts, too: its script may be between two steps just then.
	aptQuiet = 15
)

var installTmux = oneLine(fmt.Sprintf(`
	end=$(($(date +%%s)+%[2]d));
	echo "==> Installing tmux...";
	have_tmux() { tmux -V >/dev/null 2>&1; };
	fleet_lock %[1]d have_tmux;
	! have_tmux || exit 0;

	errs= roots= told= dir= sudo=;
	[ "$(id -u)" = 0 ] || sudo=sudo;
	nl=$(printf "\n.") nl=${nl%%.};
	exec 3>&1;
	cleanup() { [ -z "$dir" ] || $sudo rm -rf "$dir"; };
	trap cleanup EXIT;
	trap "exit 1" HUP INT TERM;

	# run: a command whose errors, or warnings, are kept in case all fails;
	# $err has its own.
	run() {
		err=$("$@" 2>&1 >&3 9>&-);
		rc=$?;
		[ -z "$err" ] || errs=$errs$err$nl;
		return "$rc";
	};
	pause() {
		[ "$(date +%%s)" -lt "$end" ] || return 1;
		sleep "$1";
	};

	# proc <pid>: its state and parent; fails when it is gone, a zombie or in
	# a container of this one.
	proc() {
		state= up= nested=;
		while read -r key val more; do
			case $key in
				State:) state=$val;;
				PPid:) up=$val;;
				NSpid:) nested=$more; break;;
			esac;
		done 2>/dev/null <"/proc/$1/status";
		[ -n "$state" ] && [ "$state" != Z ] && [ -z "$nested" ];
	};
	# busy: somebody's apt or dpkg is running. $roots collects the outermost
	# process each came from: the script, when one runs it.
	busy() {
		found=1;
		for p in /proc/[0-9]*; do
			name=;
			{ read -r name <"$p/comm"; } 2>/dev/null;
			case $name in apt|apt-get|dpkg) ;; *) continue;; esac;
			proc "${p##*/}" || continue;
			found=0 root=;
			while [ "${up:-0}" -gt 1 ]; do root=$up; proc "$root" || break; done;
			case " $roots " in *" $root "*) ;; *) roots="$roots $root";; esac;
		done;
		return "$found";
	};
	# recent: an apt that busy never saw has just changed something, and not one
	# of the dotfiles, which are done.
	recent() {
		set -- /var/lib/dpkg/status /var/lib/apt/lists -maxdepth 0 -newermt "-%[3]d seconds";
		[ ! -e "$HOME/.fleet/setup.done" ] || set -- "$@" -newer "$HOME/.fleet/setup.done";
		[ -n "$(find "$@" 2>/dev/null)" ];
	};
	# idle: wait until no apt is at work and the scripts that ran one are done,
	# or have left it alone for a while.
	idle() {
		quiet=0;
		while :; do
			if busy; then
				quiet=0;
			else
				alive=;
				for p in $roots; do ! proc "$p" || alive=1; done;
				[ -n "$roots" ] || ! recent || alive=1;
				[ -n "$alive" ] && [ "$quiet" -lt %[3]d ] || return 0;
				quiet=$((quiet+1));
			fi;
			[ -n "$told" ] || echo "==> Waiting for another package install to finish...";
			told=1;
			pause 1 || return 0;
			! have_tmux || return 0;
		done;
	};

	apt() { LC_ALL=C $sudo apt-get -c "$dir/apt.conf" "$@"; };
	fetch() { apt -o Debug::NoLocking=1 install -y -qq --download-only tmux >/dev/null; };
	update() { apt update -qq >/dev/null; };
	apt_tmux() {
		dir=$(mktemp -d) && chmod 755 "$dir" && mkdir -p "$dir/lists/partial" "$dir/cache/archives/partial" || return 1;
		# Docker's images clear the shared downloads after every update.
		printf "%%s\n" "#clear APT::Update::Post-Invoke;"
			"Dir::Cache \"$dir/cache\";" "Dir::Cache::archives \"archives/\";"
			"Dir::Cache::pkgcache \"pkgcache.bin\";" "Dir::Cache::srcpkgcache \"srcpkgcache.bin\";" >"$dir/apt.conf" || return 1;
		# The shared lists do if they have tmux. They are often empty or stale.
		if ! run fetch; then
			errs=;
			echo "Dir::State::lists \"$dir/lists\";" >>"$dir/apt.conf";
			# A stale third-party repo fails update where fetch still works.
			run update;
			run fetch || return 1;
		fi;
		while idle; ! have_tmux; do
			errs=;
			! run apt install -y -qq tmux || return 0;
			case $err in
				*"Could not get lock"*|*"is another process using it"*|*"locked by another process"*) ;;
				*) return 1;;
			esac;
			pause 5 || return 1;
		done;
	};

	if command -v apt-get >/dev/null 2>&1; then
		if [ -z "$sudo" ] || command -v sudo >/dev/null 2>&1; then
			! apt_tmux || exit 0;
		else
			errs="apt-get needs root, and this user has no sudo$nl";
		fi;
	fi;
	{ (apk add tmux) || (sudo apk add tmux) || (dnf install -y tmux) || (sudo dnf install -y tmux); } 2>/dev/null 9>&- && exit 0;
	echo "ERROR: failed to install tmux";
	printf "%%s" "$errs" | tail -n 10;
`, setupLockWait, tmuxInstallWait, aptQuiet))
