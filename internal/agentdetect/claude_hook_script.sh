#!/bin/sh
# fleet-man-state-hook — Claude Code lifecycle event handler.
#
# Invoked by Claude Code via the hook entries fleet-man installs in
# ~/.claude/settings.json. Writes a single-line "<state> <unix-secs>"
# file that the host reads back via `docker exec cat` to derive the
# activity tracker's per-container view of Claude's run state.
#
# Usage: fleet-man-state-hook <EventName>
#
# Ordinary tool events keep the original, two-token working/waiting signal.
# Only an exact question matcher or a cleanup boundary needs Fleet's JSON
# reader. In particular, a Bash command or notification containing the text
# AskUserQuestion cannot start an episode.

set -eu
EVENT="${1:-unknown}"
STATE_DIR="${FLEET_MAN_STATE_DIR:-/tmp/fleet-man}"
STATE_FILE="${STATE_DIR}/claude-state"

question_hook() {
  /usr/bin/fleet claude-question-hook "$EVENT" >/dev/null 2>&1 || cat >/dev/null
}

if [ "${2:-}" = question ]; then
  question_hook
  exit 0
fi

case "$EVENT" in
  PostToolUseFailure|PermissionDenied)
    question_hook
    exit 0 ;;
  UserPromptSubmit|Notification|Stop|Interrupt|StopFailure|SessionEnd|PostToolBatch)
    # Shell glob only. No extra process or JSON decoding in ordinary turns.
    set -- "$STATE_DIR"/claude-questions/live-*
    if [ -f "$1" ]; then question_hook; else cat >/dev/null; fi ;;
  *) cat >/dev/null ;;
esac

case "$EVENT" in
  UserPromptSubmit|PreToolUse|PostToolUse) STATE="working" ;;
  Notification|Stop|Interrupt)            STATE="waiting" ;;
  StopFailure|SessionEnd|PostToolBatch)    exit 0 ;;
  *)                                      STATE="unknown" ;;
esac

NOW=$(date +%s)
mkdir -p "$STATE_DIR"
TMP="${STATE_FILE}.tmp.$$"
printf '%s %s\n' "$STATE" "$NOW" > "$TMP"
mv -f "$TMP" "$STATE_FILE"
