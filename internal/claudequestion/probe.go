// Package claudequestion reports Claude's AskUserQuestion hook lifecycle
// inside a Fleet instance and resolves its live terminal on the host.
package claudequestion

import (
	"regexp"

	"github.com/BenjaminBenetti/fleet-man/internal/shellquote"
)

// Source observes the AskUserQuestion hook's metadata inside the instance.
type Source struct{}

func (Source) ID() string              { return "claude" }
func (Source) LegacyID(id string) bool { return questionID.MatchString(id) }

// HookInstallMarker identifies the settings, script and reporter installed
// together. Bump it when running instances need the hook installer to run again.
const HookInstallMarker = "claude-questions-v3"

func (Source) MissingHookScript() string {
	return `[ ! -f "${FLEET_MAN_STATE_DIR:-/tmp/fleet-man}/` + HookInstallMarker + `" ]`
}

const questionProbe = `fleet_question_live() (
  wanted_pane=${2:-} wanted_session=${3:-}
  IFS=' ' read -r pid ticks session pane pane_pid rest < "$1" || return 1
  [ -z "$wanted_pane" ] || [ "$wanted_pane" = "$pane" ] || return 1
  case "$pid:$ticks" in *[!0-9:]*|:*|*:) return 1 ;; esac
  IFS= read -r stat < "/proc/$pid/stat" 2>/dev/null || return 1
  set -- ${stat##*) }
  [ "${20:-}" = "$ticks" ] && [ "$1" != Z ] || return 1
  [ "$pane" = - ] && return 0
  format='#{session_id} #{pane_id} #{pane_pid}'
  expected="$session $pane $pane_pid"
  if [ -n "$wanted_session" ]; then
    format="$format #{session_name}"
    expected="$expected $wanted_session"
  fi
  actual=$(tmux display-message -p -t "$pane" "$format" 2>/dev/null)
  [ "$actual" = "$expected" ]
)
`

// AnyLiveScript succeeds when any valid reporter in the instance is asking.
func (Source) AnyLiveScript() string {
	return questionProbe + `(
  for f in "${FLEET_MAN_STATE_DIR:-/tmp/fleet-man}"/claude-questions/live-*; do
    [ -f "$f" ] && fleet_question_live "$f" 2>/dev/null && exit 0
  done
  exit 1
)
`
}

// VisitScript reads a bounded spool written only by a visit's
// child processes. A resolved episode can still be delivered on the first
// probe following a quick answer, or after the daemon restarts.
func (Source) VisitScript(dir, session string) string {
	return questionProbe + `(
  spool=` + shellquote.Single(dir+"/claude-questions") + `
  [ -f "$spool" ] && [ ! -L "$spool" ] || exit 0
  while read -r id pane recorded; do
    [ "$recorded" = ` + shellquote.Single(session) + ` ] || continue
    case "$id" in ''|*[!0-9a-f]*) continue ;; esac
    [ "${#id}" = 32 ] || continue
    case "$pane" in %*) number=${pane#%} ;; *) continue ;; esac
    case "$number" in ''|*[!0-9]*) continue ;; esac
    active=seen
    file="${FLEET_MAN_STATE_DIR:-/tmp/fleet-man}/claude-questions/live-$id"
    if [ -f "$file" ] && fleet_question_live "$file" "$pane" "$recorded" 2>/dev/null; then active=active; fi
    printf '%s %s %s\n' "$id" "$pane" "$active"
  done < "$spool"
)
`
}

// TargetScript is a shell predicate for an existing-only attach.
// Resolve again at attach time so a new pane with the same name cannot receive
// an old notification click.
func (Source) TargetScript(session, pane, id string) string {
	if !questionID.MatchString(id) || !tmuxPaneID.MatchString(pane) {
		return "false"
	}
	return questionProbe + `(
  f="${FLEET_MAN_STATE_DIR:-/tmp/fleet-man}"/claude-questions/live-` + id + `
  fleet_question_live "$f" ` + shellquote.Single(pane) + ` ` + shellquote.Single(session) + ` 2>/dev/null
)`
}

var questionID = regexp.MustCompile(`^[0-9a-f]{32}$`)
var tmuxPaneID = regexp.MustCompile(`^%[0-9]+$`)
