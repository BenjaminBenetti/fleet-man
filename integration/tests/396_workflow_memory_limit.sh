#!/usr/bin/env bash
# itest: k8s
# Description: a workflow's memory limit — with memory_limit_gb set below what
# one instance uses, a second run of the workflow waits to start while the
# first run's instance is measured over the limit (no client watches the
# runtime: the daemon measures for the gate), creates no instance meanwhile,
# and starts once the first run is over and its instance gone, its stage's
# clock starting then.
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

# The agent waits for a go file in its instance, so the test decides when a
# run ends, then publishes and stays, as an interactive agent does.
GO_FILE=/tmp/fleet-itest-396-go
agent_cmd='while [ ! -e '"${GO_FILE}"' ]; do sleep 1; done; printf "{\"host\":\"%s\"}" "$(hostname)" > "$FLEET_WORKFLOW_OUTPUT.tmp" && mv "$FLEET_WORKFLOW_OUTPUT.tmp" "$FLEET_WORKFLOW_OUTPUT"; exec sleep 600'
target=(--backend devcontainer)
if itest_backend_is kubernetes; then
  target=(--cluster "$(_be_cluster_id)")
fi
out=$("${FLEET_BIN}" agent create "${FLEET}" worker "${target[@]}" --command "${agent_cmd}" 2>&1) \
  || fail "agent create failed: ${out}"

# A limit of about 1 MB: any running instance is over it.
cat > "${TEST_SCRATCH_DIR}/capped.yaml" <<EOF
name: capped
entry_stage: work
memory_limit_gb: 0.001
stages:
  work:
    agent: worker
    inputs: {event: run.trigger_payload}
EOF
out=$("${FLEET_BIN}" workflow apply "${FLEET}" "${TEST_SCRATCH_DIR}/capped.yaml" 2>&1) || fail "workflow apply failed: ${out}"
assert_contains "$("${FLEET_BIN}" workflow show "${FLEET}" capped)" "memory_limit_gb: 0.001" "the limit should be saved"
bad="${TEST_SCRATCH_DIR}/bad.yaml"
sed 's/memory_limit_gb: 0.001/memory_limit_gb: -1/' "${TEST_SCRATCH_DIR}/capped.yaml" > "${bad}"
if out=$("${FLEET_BIN}" workflow apply "${FLEET}" "${bad}" 2>&1); then
  fail "a negative memory limit was taken: ${out}"
fi
assert_contains "${out}" "memory_limit_gb" "a negative limit should be refused by name"

inspect() { "${FLEET_BIN}" workflow inspect "${FLEET}" "$1"; }
run_instances() {
  jq -r --arg f "${FLEET}" --arg r "$1" '.fleets[$f].instances[]? | select(.workflow_run == $r) | .name' "${HOME}/.fleet/state.json" 2>/dev/null || true
}
# wait_visit <run> <jq test on its visit> <what> — waits for the run's visit to pass the test.
wait_visit() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    [ "$(inspect "$1" | jq -r ".visits[0] | $2")" = true ] && return 0
    [ "$(inspect "$1" | jq -r .status)" = running ] || { inspect "$1"; fail "run $1 ended before $3"; }
    sleep 2
  done
  inspect "$1" || true
  fail "run $1: timed out waiting for $3"
}
wait_status() {
  local st="" deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    st=$(inspect "$1" | jq -r .status)
    [ "${st}" != running ] && break
    sleep 3
  done
  [ "${st}" = succeeded ] || { inspect "$1" || true; fail "run $1 ended ${st}"; }
}
wait_gone() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 300) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    [ -z "$(run_instances "$1")" ] && return 0
    sleep 3
  done
  fail "run $1 left its instances behind: $(run_instances "$1" | tr '\n' ' ')"
}
epoch() { sed 's/\.[0-9]*//' <<<"$1" | jq -Rr 'fromdateiso8601'; }

info "starting the first run"
first=$("${FLEET_BIN}" workflow run "${FLEET}" capped 2>&1) || fail "workflow run failed: ${first}"
wait_visit "${first}" '.status == "running"' "its stage ran"

info "starting a second run while the first one's instance is over the limit"
second=$("${FLEET_BIN}" workflow run "${FLEET}" capped 2>&1) || fail "workflow run failed: ${second}"
wait_visit "${second}" '(.waiting // "") | test("^waiting for memory: this workflow.s runs use .* of its 1 MB limit$")' "it waited on the measured memory"
info "second run: $(inspect "${second}" | jq -r '.visits[0].waiting')"
sleep 10
assert_equals "pending" "$(inspect "${second}" | jq -r '.visits[0].status')" "the second run's stage should still wait"
assert_equals "" "$(run_instances "${second}")" "the second run should create no instance while it waits"
assert_equals "wf-${first}" "$(run_instances "${first}")" "the first run should keep its instance"
history=$("${FLEET_BIN}" workflow history "${FLEET}" capped)
grep -E "^${second} +capped +waiting for memory " <<<"${history}" >/dev/null \
  || fail "workflow history should list the second run as waiting for memory: ${history}"

info "letting the first run finish"
"${FLEET_BIN}" exec "${FLEET}/wf-${first}" -- touch "${GO_FILE}" || fail "could not let the first run finish"
wait_status "${first}"
wait_gone "${first}"
first_done=$(inspect "${first}" | jq -r .finished)

info "the second run should start now"
wait_visit "${second}" '.status == "running"' "its stage ran once there was room"
assert_equals "" "$(inspect "${second}" | jq -r '.visits[0].waiting // ""')" "the second run should no longer wait"
started=$(inspect "${second}" | jq -r '.visits[0].started')
[ "$(epoch "${started}")" -ge "$(( $(epoch "${first_done}") - 1 ))" ] \
  || fail "the second run's stage clock started at ${started}, before the first run ended at ${first_done}"
"${FLEET_BIN}" exec "${FLEET}/wf-${second}" -- touch "${GO_FILE}" || fail "could not let the second run finish"
wait_status "${second}"
wait_gone "${second}"

pass "a run waits for memory while its workflow's runs use more than the limit, and starts once there is room"
