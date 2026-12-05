#!/usr/bin/env bash
# itest: k8s
# Description: stopping a workflow run by hand — `fleet workflow stop` ends a
# run whose agent is still working as "stopped", cancels its stage, ends the
# agent's session and destroys the run's instance. Stopping it again changes
# nothing, and another fleet's or an unknown run is refused.
set -euo pipefail

source "$(dirname "$0")/../common.sh"

itest_cleanup() {
  pkill -f "${FLEET_BIN} server" >/dev/null 2>&1 || true
}
itest_begin

setup_automation_test

info "killing any lingering daemon so we cold-spawn one"
pkill -f "${FLEET_BIN} server" >/dev/null 2>&1 || true
deadline=$(( $(date +%s) + $(_scale_timeout 5) ))
while [ "$(date +%s)" -lt "${deadline}" ]; do
  [ "$(server_count)" = "0" ] && break
  sleep 0.2
done

FLEET="${FIXTURE_REPO_NAME}"
cat > "${HOME}/.fleet/state.json" <<EOF
{
  "fleets": {
    "${FLEET}": {
      "name": "${FLEET}",
      "remote": "${FIXTURE_REPO_URL}",
      "settings": {},
      "instances": []
    }
  }
}
EOF

# The agent never publishes: only a stop ends the run.
target=(--backend devcontainer)
if itest_backend_is kubernetes; then
  target=(--cluster "$(_be_cluster_id)")
fi
out=$("${FLEET_BIN}" agent create "${FLEET}" worker "${target[@]}" --command 'exec sleep 3600' 2>&1) \
  || fail "agent create failed: ${out}"
cat > "${TEST_SCRATCH_DIR}/endless.yaml" <<EOF
name: endless
entry_stage: work
stages:
  work:
    agent: worker
    inputs: {event: run.trigger_payload}
EOF
out=$("${FLEET_BIN}" workflow apply "${FLEET}" "${TEST_SCRATCH_DIR}/endless.yaml" 2>&1) || fail "workflow apply failed: ${out}"

inspect() { "${FLEET_BIN}" workflow inspect "${FLEET}" "$1"; }
run_instances() {
  jq -r --arg f "${FLEET}" --arg r "$1" '.fleets[$f].instances[]? | select(.workflow_run == $r) | .name' "${HOME}/.fleet/state.json" 2>/dev/null || true
}

info "starting a run"
run=$("${FLEET_BIN}" workflow run "${FLEET}" endless 2>&1) || fail "workflow run failed: ${run}"
deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
while [ "$(inspect "${run}" | jq -r '.visits[0].status')" != running ]; do
  [ "$(date +%s)" -lt "${deadline}" ] || { inspect "${run}" || true; fail "the run's stage never ran"; }
  [ "$(inspect "${run}" | jq -r .status)" = running ] || { inspect "${run}"; fail "the run ended before its stage ran"; }
  sleep 2
done
instance="wf-${run}"
assert_equals "${instance}" "$(run_instances "${run}")" "the run should have its instance"
session=$(inspect "${run}" | jq -r '.visits[0].session // "agent"')
"${FLEET_BIN}" exec "${FLEET}/${instance}" -- tmux has-session -t "=${instance}~${session}" \
  || fail "the agent's session ${session} should be running"

info "refusing to stop a run from another fleet or one that does not exist"
if out=$("${FLEET_BIN}" workflow stop no-such-fleet "${run}" 2>&1); then
  fail "stopped a run from another fleet: ${out}"
fi
if out=$("${FLEET_BIN}" workflow stop "${FLEET}" 000000000000000000000000 2>&1); then
  fail "stopped a run that does not exist: ${out}"
fi
assert_equals running "$(inspect "${run}" | jq -r .status)" "a refused stop should leave the run running"

info "stopping the run"
out=$("${FLEET_BIN}" workflow stop "${FLEET}" "${run}" 2>&1) || fail "workflow stop failed: ${out}"
[ "${out}" = stopped ] || [ "${out}" = stopping ] || fail "workflow stop printed ${out}"
deadline=$(( $(date +%s) + $(_scale_timeout 60) ))
while [ "$(inspect "${run}" | jq -r .status)" != stopped ]; do
  [ "$(date +%s)" -lt "${deadline}" ] || { inspect "${run}" || true; fail "the run never stopped"; }
  sleep 1
done
assert_equals cancelled "$(inspect "${run}" | jq -r '.visits[0].status')" "the stage should be cancelled"
[ "$(inspect "${run}" | jq -r '.finished // ""')" != "" ] || fail "a stopped run should have finished"

deadline=$(( $(date +%s) + $(_scale_timeout 300) ))
while [ -n "$(run_instances "${run}")" ]; do
  [ "$(date +%s)" -lt "${deadline}" ] || fail "the stopped run left its instance behind: $(run_instances "${run}")"
  sleep 3
done
history=$("${FLEET_BIN}" workflow history "${FLEET}" endless)
grep -E "^${run} +endless +stopped " <<<"${history}" >/dev/null \
  || fail "workflow history should list the run as stopped: ${history}"

info "stopping it again changes nothing"
out=$("${FLEET_BIN}" workflow stop "${FLEET}" "${run}" 2>&1) || fail "a second stop failed: ${out}"
assert_equals stopped "${out}" "a second stop should report how the run ended"
[ ! -e "${HOME}/.fleet/automation/workflows/${run}.stop" ] || fail "a stop request stayed behind"

pass "a stopped run ends as stopped, cancels its stage and destroys its instance"
