#!/usr/bin/env bash
# itest: k8s
# Description: a workflow that starts another — a decision's "ship" case runs a
# start stage, which creates no instance: the run it starts gets the stage's
# inputs as its trigger payload, the stage after it reads which run that is, and
# `fleet workflow inspect` names each run in the other. fleetd is killed
# (SIGKILL) and started again while both runs are unfinished: both go on, and
# there is still one started run. The first run ends without waiting for the
# started one, which then succeeds. The "hold" case starts nothing. A workflow
# that a stage starts cannot be deleted, and one that starts a workflow the
# fleet does not have cannot be saved.
set -euo pipefail

source "$(dirname "$0")/../common.sh"

itest_cleanup() {
  pkill -f "${FLEET_BIN} server" >/dev/null 2>&1 || true
}
itest_begin

setup_automation_test

info "killing any lingering daemon so we cold-spawn one"
itest_stop_daemons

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

# read answers ship or hold, as its event says. report and deploy publish what
# they read, once their instance has the go file: both runs stay unfinished
# until the test lets each go on.
GO_FILE=/tmp/fleet-itest-398-go
agent_cmd='d=$(basename "$(dirname "$FLEET_WORKFLOW_OUTPUT")"); out="$FLEET_WORKFLOW_OUTPUT"; case "$d" in *-read-*) if grep -q "\"ship\": *true" "$FLEET_WORKFLOW_INPUT"; then v=ship; else v=hold; fi; printf "{\"verdict\":\"%s\"}" "$v" > "$out.tmp";; *) while [ ! -e '"${GO_FILE}"' ]; do sleep 1; done; { printf "{\"got\":"; cat "$FLEET_WORKFLOW_INPUT"; printf "}"; } > "$out.tmp";; esac; mv "$out.tmp" "$out"; exec sleep 600'
target=(--backend devcontainer)
if itest_backend_is kubernetes; then
  target=(--cluster "$(_be_cluster_id)")
fi
out=$("${FLEET_BIN}" agent create "${FLEET}" worker "${target[@]}" --command "${agent_cmd}" 2>&1) \
  || fail "agent create failed: ${out}"

cat > "${TEST_SCRATCH_DIR}/deploy.yaml" <<EOF
name: deploy
entry_stage: deploy
stages:
  deploy:
    agent: worker
    inputs: {event: run.trigger_payload}
EOF
cat > "${TEST_SCRATCH_DIR}/review.yaml" <<EOF
name: review
entry_stage: read
stages:
  read:
    agent: worker
    inputs: {event: run.trigger_payload}
  hand_over:
    start: {workflow: deploy}
    inputs: {event: run.trigger_payload, review: stages.read.output}
  report:
    agent: worker
    inputs: {started: stages.hand_over.output}
decisions:
  verdict:
    from: read
    field: verdict
    cases:
      ship: {to: hand_over}
      hold: {finish: succeeded}
EOF
apply() { "${FLEET_BIN}" workflow apply "${FLEET}" "${TEST_SCRATCH_DIR}/$1.yaml" 2>&1; }

info "a workflow that starts one the fleet does not have is refused"
if out=$(apply review); then
  fail "saved a workflow that starts a missing one: ${out}"
fi
assert_contains "${out}" 'stage hand_over starts workflow "deploy", which the fleet does not have' "the refusal should name what is missing"
out=$(apply deploy) || fail "workflow apply deploy failed: ${out}"
out=$(apply review) || fail "workflow apply review failed: ${out}"

info "deleting a workflow that a stage starts is refused"
if out=$("${FLEET_BIN}" workflow delete "${FLEET}" deploy 2>&1); then
  fail "deleted a workflow that another one starts: ${out}"
fi
assert_contains "${out}" 'workflow "deploy" is started by workflow "review" stage hand_over' "the refusal should name what starts it"
"${FLEET_BIN}" workflow show "${FLEET}" deploy >/dev/null || fail "the refused delete removed the workflow"

inspect() { "${FLEET_BIN}" workflow inspect "${FLEET}" "$1"; }
run_status() { inspect "$1" | jq -r .status; }
# stage_field <run> <stage> <field> — a field of the stage's only visit.
stage_field() { inspect "$1" | jq -c --arg s "$2" ".visits[] | select(.stage == \$s) | .$3"; }
run_instances() {
  jq -r --arg f "${FLEET}" --arg r "$1" '.fleets[$f].instances[]? | select(.workflow_run == $r) | .name' "${HOME}/.fleet/state.json" 2>/dev/null || true
}
# deploys — the IDs of the deploy workflow's runs, one per line.
deploys() { "${FLEET_BIN}" workflow history "${FLEET}" deploy | awk 'NR > 1 { print $1 }'; }
# wait_stage <run> <stage> — waits until the stage's agent runs.
wait_stage() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
  while [ "$(stage_field "$1" "$2" status)" != '"running"' ]; do
    [ "$(run_status "$1")" = running ] || { inspect "$1"; fail "run $1 ended before its stage $2 ran"; }
    [ "$(date +%s)" -lt "${deadline}" ] || { inspect "$1"; fail "stage $2 of run $1 never ran"; }
    sleep 2
  done
}
# wait_succeeded <run>
wait_succeeded() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 600) ))
  while [ "$(run_status "$1")" = running ]; do
    [ "$(date +%s)" -lt "${deadline}" ] || { inspect "$1"; fail "run $1 never ended"; }
    sleep 2
  done
  [ "$(run_status "$1")" = succeeded ] || { inspect "$1"; fail "run $1 ended $(run_status "$1")"; }
}
# let_go <run> — lets the run's waiting agent publish. Tried again: a daemon
# that was just started may not reach the instance yet.
let_go() {
  local deadline
  deadline=$(( $(date +%s) + $(_scale_timeout 120) ))
  until "${FLEET_BIN}" exec "${FLEET}/wf-$1" -- touch "${GO_FILE}" >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "${deadline}" ] || fail "could not let run $1 go on"
    sleep 2
  done
}

info "one run per case of the decision"
ship_event='{"ship":true,"note":"a < b & c","n":7}'
printf '%s' "${ship_event}" > "${TEST_SCRATCH_DIR}/ship.json"
printf '{"ship":false}' > "${TEST_SCRATCH_DIR}/hold.json"
run=$("${FLEET_BIN}" workflow run "${FLEET}" review --input "${TEST_SCRATCH_DIR}/ship.json" 2>&1) || fail "workflow run failed: ${run}"
hold=$("${FLEET_BIN}" workflow run "${FLEET}" review --input "${TEST_SCRATCH_DIR}/hold.json" 2>&1) || fail "workflow run failed: ${hold}"
wait_stage "${run}" report

info "each run names the other"
started=$(stage_field "${run}" hand_over output)
child=$(jq -r .run_id <<<"${started}")
assert_equals "$(jq -nc --arg id "${child}" '{workflow: "deploy", run_id: $id}' | jq -cS .)" "$(jq -cS . <<<"${started}")" "the stage's result should say which run it started"
assert_equals "$(jq -ncS --arg id "${run}" '{run_id: $id, workflow: "review", stage: "hand_over", round: 1}')" \
  "$(inspect "${child}" | jq -cS .started_by)" "the started run should say what started it"
assert_equals null "$(inspect "${run}" | jq -c .started_by)" "no run started the first one"
assert_equals "$(jq -cS . <<<"${started}")" "$(stage_field "${run}" report inputs.started | jq -cS .)" "the next stage should read which run it is"
want=$(jq -cS '{event: ., review: {verdict: "ship"}}' <<<"${ship_event}")
assert_equals "${want}" "$(inspect "${child}" | jq -cS .trigger_payload)" "the started run's payload should be the stage's inputs"
assert_equals '""' "$(stage_field "${run}" hand_over instance)" "a start stage should run in no instance"
assert_equals "wf-${run}" "$(run_instances "${run}")" "the start stage should add no instance"

info "killing fleetd while both runs are unfinished, and starting it again"
wait_stage "${child}" deploy
assert_equals running "$(run_status "${run}")" "the first run should be unfinished"
old_pid=$(pgrep -f "${FLEET_BIN} server" | head -n 1 || true)
[ -n "${old_pid}" ] || fail "no daemon to kill"
pkill -KILL -f "${FLEET_BIN} server" >/dev/null 2>&1 || true
deadline=$(( $(date +%s) + $(_scale_timeout 10) ))
while [ "$(server_count)" != "0" ]; do
  [ "$(date +%s)" -lt "${deadline}" ] || fail "fleetd survived SIGKILL"
  sleep 0.2
done
"${FLEET_BIN}" ls "${FLEET}" >/dev/null 2>&1 || true
new_pid=$(pgrep -f "${FLEET_BIN} server" | head -n 1 || true)
[ -n "${new_pid}" ] && [ "${new_pid}" != "${old_pid}" ] || fail "fleetd did not come back as a new process"
# A run is looked at every second: time for the restarted daemon to do anything
# twice.
sleep 5
assert_equals running "$(run_status "${run}")" "the first run should go on after the restart"
assert_equals running "$(run_status "${child}")" "the started run should go on after the restart"
assert_equals "${child}" "$(deploys)" "the restart should start no other run"

info "the first run ends without waiting for the one it started"
let_go "${run}"
wait_succeeded "${run}"
assert_equals running "$(run_status "${child}")" "the started run should still be running"
let_go "${child}"
wait_succeeded "${child}"
assert_equals "${want}" "$(stage_field "${child}" deploy output.got.event | jq -cS .)" "the started run's agent should have read the payload"

info "the other case starts nothing"
wait_succeeded "${hold}"
assert_equals '["read"]' "$(inspect "${hold}" | jq -c '[.visits[].stage]')" "the hold case should run no other stage"
assert_equals "${child}" "$(deploys)" "one run should have been started in all"

pass "a start stage starts one run of another workflow, on its case only, across a daemon restart"
