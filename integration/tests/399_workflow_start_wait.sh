#!/usr/bin/env bash
# itest: no-docker
# Description: a workflow that waits for the ones it starts — each start stage
# with `wait` ends with the started run's status and what its workflow returns,
# not its other stages' results; a decision reads that status and a stage after
# it a field of the result. A decision on a start stage that does not wait, and
# workflows that would wait for each other in a circle, are refused. Every stage
# is a notify or start stage, so no instance is created.
set -euo pipefail

source "$(dirname "$0")/../common.sh"

itest_cleanup() {
  pkill -f "${FLEET_BIN} server" >/dev/null 2>&1 || true
}
itest_begin
setup_test
itest_stop_daemons

FLEET="${FIXTURE_REPO_NAME}"
cat > "${HOME}/.fleet/state.json" <<JSON
{"fleets": {"${FLEET}": {"name": "${FLEET}", "remote": "${FIXTURE_REPO_URL}", "settings": {}, "instances": []}}}
JSON

flow() { cat > "${TEST_SCRATCH_DIR}/$1.yaml"; }
apply() { "${FLEET_BIN}" workflow apply "${FLEET}" "${TEST_SCRATCH_DIR}/$1.yaml" 2>&1; }

flow build <<'YAML'
name: build
entry_stage: tag
returns: {built: stages.tag.output}
stages:
  tag:
    notify: {message: "v{{event.n.event.n}}"}
    inputs: {event: run.trigger_payload}
  noise:
    notify: {message: "internal"}
    inputs: {tag: stages.tag.output}
YAML
flow release <<'YAML'
name: release
entry_stage: build
returns: {build: stages.build.output}
stages:
  build:
    start: {workflow: build, wait: true}
    inputs: {n: run.trigger_payload}
YAML
flow review <<'YAML'
name: review
entry_stage: release
stages:
  release:
    start: {workflow: release, wait: true}
    inputs: {event: run.trigger_payload}
  good:
    notify: {message: "{{release.status}} {{release.result.build.result.built.message}}"}
    inputs: {release: stages.release.output}
decisions:
  ended:
    from: release
    field: status
    cases:
      succeeded: {to: good}
      failed: {finish: failed}
      needs_attention: {finish: needs_attention}
      stopped: {finish: needs_attention}
YAML
for w in build release review; do
  out=$(apply "$w") || fail "workflow apply $w failed: ${out}"
done
assert_contains "$("${FLEET_BIN}" workflow show "${FLEET}" release)" "wait: true" "the saved definition should say that it waits"

info "a decision on a start stage that does not wait is refused"
sed 's/, wait: true//' "${TEST_SCRATCH_DIR}/review.yaml" > "${TEST_SCRATCH_DIR}/nowait.yaml"
if out=$(apply nowait); then fail "saved a decision on a start stage that does not wait: ${out}"; fi
assert_contains "${out}" "a start stage that does not wait" "the refusal should say why"

info "workflows that would wait for each other in a circle are refused"
flow loop <<'YAML'
name: build
entry_stage: again
stages:
  again:
    start: {workflow: review, wait: true}
    inputs: {event: run.trigger_payload}
YAML
if out=$(apply loop); then fail "saved a circle of waits: ${out}"; fi
assert_contains "${out}" "build → review → release → build" "the refusal should show the circle"

info "a run gets what the runs it waited for returned"
printf '{"n":7}' > "${TEST_SCRATCH_DIR}/input.json"
run=$("${FLEET_BIN}" workflow run "${FLEET}" review --input "${TEST_SCRATCH_DIR}/input.json" 2>&1) || fail "workflow run failed: ${run}"
inspect() { "${FLEET_BIN}" workflow inspect "${FLEET}" "$1"; }
deadline=$(( $(date +%s) + $(_scale_timeout 60) ))
while [ "$(inspect "${run}" | jq -r .status)" = running ]; do
  [ "$(date +%s)" -lt "${deadline}" ] || { inspect "${run}"; fail "the run never ended"; }
  sleep 0.5
done
done_run=$(inspect "${run}")
assert_equals succeeded "$(jq -r .status <<<"${done_run}")" "the run's status"
assert_equals "succeeded v7" "$(jq -r '.notifications[0].message' <<<"${done_run}")" "a later stage should read the returned result"
output=$(jq -c '.visits[] | select(.stage == "release") | .output' <<<"${done_run}")
child=$(jq -r .run_id <<<"${output}")
assert_equals '{"built":{"message":"v7"}}' "$(jq -c .result.build.result <<<"${output}")" "only what build returns"
assert_not_contains "${output}" "internal" "the other stages' results should stay out"
assert_equals "$(jq -cS .result <<<"${output}")" "$(inspect "${child}" | jq -cS .result)" "the stage's result should hold the started run's"
assert_equals '[]' "$(jq -c '[.fleets[].instances[]?]' "${HOME}/.fleet/state.json")" "no instance should have been created"

pass "start stages that wait get the status and the returned result of the run they started"
