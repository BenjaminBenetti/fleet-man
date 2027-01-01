#!/usr/bin/env bash
# itest: no-docker
# Description: `fleet --help` and every subcommand --help exit 0 and surface their usage.
set -euo pipefail

source "$(dirname "$0")/../common.sh"
itest_begin

# This test is pure CLI surface — no devcontainer, no docker — so we
# skip setup_test (it would just wipe ~/.fleet for nothing).

# ===========================================
# Root help
# ===========================================
info "fleet --help"
root_help=$("${FLEET_BIN}" --help)
assert_contains "${root_help}" 'Run `fleet` or `fleet gui` to open the desktop GUI' "root help missing default GUI"
assert_contains "${root_help}" 'Run `fleet tui`' "root help missing terminal UI"
assert_contains "${root_help}" "Available Commands:"        "root help missing commands header"

# Each visible subcommand we ship must appear in the Available Commands block.
# This protects against accidentally dropping one from NewRootCmd. The
# `_create-instance` command is intentionally Hidden, so it's not asserted.
for sub in gui tui up stop start down destroy list exec code logs status port-forward shell copy open; do
  assert_contains "${root_help}" "  ${sub} " "root help missing subcommand: ${sub}"
done

# The hidden internal command must NOT show in the public help — surfacing
# it would invite users to call it directly, breaking the TUI contract.
assert_not_contains "${root_help}" "_create-instance" "internal command should remain hidden"
# So must the in-pod commands (a pod's PID 1, its Jobs' process and its agent,
# the in-instance browser proxy and landing page, apt's proxy probe, and the
# editor's Remote-SSH plumbing: ssh's ProxyCommand and the in-instance ssh server).
for internal in exec-as pod-init pod-job pod-agent kube-exec browser-proxy landing-page net-probe ssh-proxy ssh-server; do
  assert_not_contains "${root_help}" "${internal}" "in-pod command ${internal} should remain hidden"
done

# ===========================================
# Per-subcommand help. Each must succeed and contain its own short text.
# Tuple format: <command>|<expected substring>
# ===========================================
declare -a checks=(
  "gui|Open the desktop GUI"
  "tui|Open the terminal UI in tmux"
  "up|Spawn a new instance"
  "stop|Stop a devcontainer instance"
  "start|Start an existing stopped"
  "down|Stop and remove an instance"
  "destroy|Remove a fleet"
  "list|List devcontainer instances"
  "exec|Execute a command inside an instance"
  "logs|Show logs for an instance"
  "status|Show fleet-wide status summary"
  # copy/open tailor their long help to where they run (host vs in-instance);
  # these needles appear in both forms.
  "copy|Copy a file or directory between"
  "open|to your machine, then open it"
)

for entry in "${checks[@]}"; do
  cmd="${entry%%|*}"
  expected="${entry#*|}"
  info "fleet ${cmd} --help"
  out=$("${FLEET_BIN}" "${cmd}" --help)
  assert_contains "${out}" "${expected}" "${cmd} --help missing expected text"
  assert_contains "${out}" "Usage:"        "${cmd} --help missing Usage block"
done

# Both GUI entry points accept the launch flags. An invalid target stops
# before a display or Electron is needed.
for cmd in "" gui; do
  if out=$("${FLEET_BIN}" ${cmd:+"${cmd}"} -f --desktop invalid 2>&1); then
    fail "fleet ${cmd} accepted an invalid desktop target"
  fi
  assert_contains "${out}" "--desktop needs fleet/instance/session-id" "fleet ${cmd} did not pass the flags to the GUI"
done
plugin_help=$("${FLEET_BIN}" gui plugin --help)
assert_contains "${plugin_help}" "fleet gui plugin" "GUI plugin commands missing"

# `ls` is the alias for `list` — verify it resolves to the same command.
info "fleet ls --help (alias)"
ls_help=$("${FLEET_BIN}" ls --help)
assert_contains "${ls_help}" "List devcontainer instances" "ls alias should resolve to list"

# Up advertises its flags so users discover --repo / --branch.
info "fleet up --help advertises flags"
up_help=$("${FLEET_BIN}" up --help)
assert_contains "${up_help}" "--repo"   "up --help missing --repo flag"
assert_contains "${up_help}" "--branch" "up --help missing --branch flag"

pass "CLI --help works for root and all subcommands"
