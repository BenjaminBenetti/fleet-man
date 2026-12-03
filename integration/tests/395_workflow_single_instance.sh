#!/usr/bin/env bash
# itest: k8s
# Description: where workflow stages run — a run of a three-stage pipeline
# creates one instance (wf-<run>) and runs every stage there in a tmux session
# of its own (plan-1, build-1, check-1), so each stage finds the files the ones
# before it wrote; the session of a stage that published is ended while the run
# goes on, and the instance is destroyed once the run is over. The same
# pipeline with instance_per_stage: true gives each stage an instance of its
# own, with a fresh workspace, each destroyed after its stage.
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

# The agent notes its visit in stages.log in the workspace, publishes how many
# visits that file holds and where it ran, then stays, as an interactive agent
# does: Fleet ends its session. A shared run's check stage waits for a go file
# first, so the test can look at the instance while the run is still going.
GO_FILE=/tmp/fleet-itest-395-go
agent_cmd='d=$(basename "$(dirname "$FLEET_WORKFLOW_OUTPUT")"); case "$d" in *-check-*) while [ ! -e '"${GO_FILE}"' ]; do sleep 1; done;; esac; echo "$d" >> stages.log; printf "{\"seen\":%s,\"host\":\"%s\"}" "$(wc -l < stages.log)" "$(hostname)" > "$FLEET_WORKFLOW_OUTPUT.tmp" && mv "$FLEET_WORKFLOW_OUTPUT.tmp" "$FLEET_WORKFLOW_OUTPUT"; exec sleep 600'
target=(--backend devcontainer)
if itest_backend_is kubernetes; then
  target=(--cluster "$(_be_cluster_id)")
fi
out=$("${FLEET_BIN}" agent create "${FLEET}" worker "${target[@]}" --command "${agent_cmd}" 2>&1) \
  || fail "agent create failed: ${out}"

pipeline() { # <name> [extra yaml line]
  cat > "${TEST_SCRATCH_DIR}/$1.yaml" <<EOF
name: $1
entry_stage: plan
stages:
  plan:
    agent: worker
    inputs: {event: run.trigger_payload}
  build:
    agent: worker
    inputs: {plan: stages.plan.output}
  check:
    agent: worker
    inputs: {build: stages.build.output}
${2:-}
EOF
  out=$("${FLEET_BIN}" workflow apply "${FLEET}" "${TEST_SCRATCH_DIR}/$1.yaml" 2>&1) || fail "workflow apply $1 failed: ${out}"
}
pipeline shared
pipeline apart "instance_per_stage: true"
assert_contains "$("${FLEET_BIN}" workflow show "${FLEET}" apart)" "instance_per_stage: true" "the setting should be saved"
if "${FLEET_BIN}" workflow show "${FLEET}" shared | grep -q instance_per_stage; then
  fail "a single-instance workflow should not spell out the default"
fi

inspect() { "${FLEET_BIN}" workflow inspect "${FLEET}" "$1"; }
# run_instances <run> — the run's instances in the state, one per line.
run_instances() {
  jq -r --arg f "${FLEET}" --arg r "$1" '.fleets[$f].instances[]? | select(.workflow_run == $r) | .name' "${HOME}/.fleet/state.json" 2>/dev/null || true
}
# wait_status <run> — waits for the run to end, and fails unless it succeeded.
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
# wait_gone <run> — waits until none of the run's instances is left.
wait_gone() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 300) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    [ -z "$(run_instances "$1")" ] && return 0
    sleep 3
  done
  fail "run $1 left its instances behind: $(run_instances "$1" | tr '\n' ' ')"
}
duration() { inspect "$1" | jq -r '[.finished, .started] | map(sub("\\.[0-9]+"; "") | fromdateiso8601) | .[0] - .[1]'; }

# --- single instance ---
info "running the shared pipeline"
run=$("${FLEET_BIN}" workflow run "${FLEET}" shared 2>&1) || fail "workflow run failed: ${run}"
inst="wf-${run}"
# Wait for check, which holds until the go file is there.
deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
while [ "$(date +%s)" -lt "${deadline}" ]; do
  [ "$(inspect "${run}" | jq -r '[.visits[] | select(.stage == "check" and .status == "running")] | length')" = 1 ] && break
  [ "$(inspect "${run}" | jq -r .status)" = running ] || { inspect "${run}"; fail "the shared run ended early"; }
  sleep 3
done
assert_equals "${inst}" "$(run_instances "${run}" | tr '\n' ' ' | sed 's/ $//')" "the run should have exactly one instance"
# The finished stages' sessions end on the next ticks; check's is there.
session_up() { "${FLEET_BIN}" exec "${FLEET}/${inst}" -- tmux has-session -t "=${inst}~$1" >/dev/null 2>&1; }
deadline=$(( $(date +%s) + $(_scale_timeout 30) ))
while [ "$(date +%s)" -lt "${deadline}" ]; do
  session_up plan-1 || session_up build-1 || break
  sleep 2
done
session_up plan-1 && fail "plan's session outlived its stage"
session_up build-1 && fail "build's session outlived its stage"
session_up check-1 || fail "check's session is not running in ${inst}"
"${FLEET_BIN}" exec "${FLEET}/${inst}" -- touch "${GO_FILE}" || fail "could not let check go on"
wait_status "${run}"
visits=$(inspect "${run}" | jq -c '[.visits[] | {stage, instance, session, seen: .output.seen, host: .output.host}]')
info "shared visits: ${visits}"
assert_equals "plan ${inst} plan-1 1|build ${inst} build-1 2|check ${inst} check-1 3" \
  "$(printf '%s' "${visits}" | jq -r 'map("\(.stage) \(.instance) \(.session) \(.seen)") | join("|")')" \
  "every stage should run in the run's instance, in a session of its own, and see the stages before it"
assert_equals 1 "$(printf '%s' "${visits}" | jq -r 'map(.host) | unique | length')" "every stage should run on one host"
wait_gone "${run}"
shared_secs=$(duration "${run}")

# --- an instance per stage ---
info "running the pipeline with an instance per stage"
apart=$("${FLEET_BIN}" workflow run "${FLEET}" apart 2>&1) || fail "workflow run failed: ${apart}"
wait_status "${apart}"
visits=$(inspect "${apart}" | jq -c '[.visits[] | {stage, instance, session, seen: .output.seen}]')
info "apart visits: ${visits}"
assert_equals "plan wf-${apart}-1  1|build wf-${apart}-2  1|check wf-${apart}-3  1" \
  "$(printf '%s' "${visits}" | jq -r 'map("\(.stage) \(.instance) \(.session // "") \(.seen)") | join("|")')" \
  "each stage should run in an instance of its own, with a fresh workspace"
wait_gone "${apart}"
apart_secs=$(duration "${apart}")

info "three stages: ${shared_secs}s in one instance (check held for the test's look), ${apart_secs}s with an instance each"
pass "a run's stages share one instance, or get one each"
