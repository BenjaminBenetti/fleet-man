#!/usr/bin/env bash
# itest: k8s
# Description: Claude Code mount appears in the container at the expected path.
set -euo pipefail

source "$(dirname "$0")/../common.sh"
itest_begin

setup_agent_test
seed_fleet_settings "${FIXTURE_REPO_NAME}" true false /home/node
legacy='{"disabledMcpjsonServers":["historical-fixture"]}'
legacy_dir=$(itest_share_dir "${FIXTURE_REPO_NAME}" files)
mkdir -p "${legacy_dir}"
printf '%s' "${legacy}" > "${legacy_dir}/claude-settings.local.json"

info "fleet up alpha (claude mount enabled)"
fleet_up alpha

info "asserting /home/node/.claude is a directory inside the container"
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- test -d /home/node/.claude \
  || fail "/home/node/.claude is missing or not a directory"

info "asserting /home/node/.claude is a real bind mount"
mountinfo=$("${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- cat /proc/self/mountinfo)
assert_contains "${mountinfo}" " /home/node/.claude " "claude dir is not a mount point"

info "asserting /home/node/.claude.json symlink points into the shared files mount"
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- test -L /home/node/.claude.json \
  || fail "/home/node/.claude.json is not a symlink"
link_target=$("${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- readlink /home/node/.claude.json)
assert_contains "${link_target}" "/fleet-mounts/files/.claude.json" \
  "symlink target should land under /fleet-mounts/files"

info "asserting host-side fleet mount root exists"
assert_file_exists "$(itest_share_dir "${FIXTURE_REPO_NAME}" .claude)"
assert_file_exists "$(itest_share_dir "${FIXTURE_REPO_NAME}" files/.claude.json)"

# Read in a fresh process each time. The same exec path reaches a Docker
# bind, a shared PVC or a per-instance disk on the Kubernetes copy tier.
read_settings() {
  "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/$1" -- sh -ec '
    p=.claude/settings.local.json
    test -f "$p" && test ! -L "$p" && test "$(stat -c %u "$p")" = "$(id -u)" && git check-ignore -q -- "$p" && cat "$p"'
}

wait_settings() {
  local instance="$1" expected="$2" deadline
  deadline=$((SECONDS + $(_scale_timeout 60)))
  until [[ "$(read_settings "${instance}")" == "${expected}" ]]; do
    (( SECONDS < deadline )) || fail "settings did not converge in ${instance}"
    sleep 1
  done
}

fleet_up beta
assert_equals "${legacy}" "$(read_settings alpha)" "the old shared file seeded the project"
assert_equals "${legacy}" "$(read_settings beta)" "sibling has a separate regular file"

settings='{"enabledMcpjsonServers":["fixture-yes"],"disabledMcpjsonServers":["fixture-no"],"futureSetting":{"n":17}}'
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- sh -ec '
  umask 077
  tmp=$(mktemp .claude/save.XXXXXX)
  printf "%s" "$1" > "$tmp"
  mv "$tmp" .claude/settings.local.json' writer "${settings}"
wait_settings beta "${settings}"
for instance in alpha beta; do
  assert_equals "${settings}" "$(read_settings "${instance}")" "second reader sees approval, rejection and unknown setting"
done

info "restart the test daemon before editing the sibling"
itest_stop_daemons 30
updated='{"enabledMcpjsonServers":["fixture-yes"],"disabledMcpjsonServers":["fixture-no","fixture-two"],"futureSetting":{"n":19}}'
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/beta" -- sh -ec 'printf "%s" "$1" > .claude/settings.local.json' writer "${updated}"
wait_settings alpha "${updated}"
"${FLEET_BIN}" rebuild "${FIXTURE_REPO_NAME}/alpha"
assert_equals "${updated}" "$(read_settings alpha)" "approval and rejections survived rebuild"
final='{"disabledMcpjsonServers":["fixture-no","fixture-two"],"futureSetting":{"n":23}}'
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/alpha" -- sh -ec 'printf "%s" "$1" > .claude/settings.local.json' writer "${final}"
"${FLEET_BIN}" down "${FIXTURE_REPO_NAME}/alpha"
fleet_up alpha
assert_equals "${final}" "$(read_settings alpha)" "new checkout restored the edit immediately before down"
wait_settings beta "${final}"
assert_equals "${legacy}" "$(cat "${legacy_dir}/claude-settings.local.json")" "the old backing retains its historical choices"

info "an instance from before project sync: its link to the fleet's shared file joins"
old_link='{"permissions":{"allow":["Bash(legacy)"]}}'
# Link first, then drop the receipt: a pass in between sees a link it does not
# own and leaves it alone.
"${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/beta" -- sh -ec '
  printf "%s" "$1" > /fleet-mounts/files/claude-settings.local.json
  ln -sfn /fleet-mounts/files/claude-settings.local.json .claude/settings.local.json
  rm -f .git/fleet-project-settings-*.json' writer "${old_link}"
joined='{"disabledMcpjsonServers":["fixture-no","fixture-two"],"futureSetting":{"n":23},"permissions":{"allow":["Bash(legacy)"]}}'
wait_settings beta "${joined}"
wait_settings alpha "${joined}"

pass "shared home login and regular, synchronized checkout settings"
