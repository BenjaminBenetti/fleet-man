#!/usr/bin/env bash
# itest: devcontainer-only: verifies shared host Docker socket filtering, which pod-local sidecars do not use
# Description: watch a real Compose project through up, a crash, stop, down and up again. Exercise the map, actions and logs over gRPC.
set -euo pipefail

source "$(dirname "$0")/../common.sh"
project="av-daemon-test-${RANDOM}-$$"
inst="${FIXTURE_REPO_NAME}/alpha"
in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
itest_cleanup() {
  # The project's engine is shared, so these outlive the devcontainer.
  if [ -n "${created:-}" ]; then
    in_instance docker compose -p "${project}" down -t 1 --remove-orphans -v >/dev/null 2>&1 || true
  fi
}
itest_begin
FIXTURE_SRC="${INTEGRATION_DIR}/fixture-dood" setup_test
fleet_up alpha
created=1
in_instance sh -c 'cat >compose.yaml' <<YAML
name: ${project}
services:
  web:
    image: nginx:alpine
  seed:
    image: alpine:3.20
    command: ["echo", "seeded"]
  worker:
    image: alpine:3.20
    depends_on:
      web: {condition: service_started}
      seed: {condition: service_completed_successfully}
    command:
      - sh
      - -c
      - |
        echo started
        echo password=qa-log-marker
        trap 'exit 0' TERM
        while [ ! -f /tmp/crash ]; do sleep 0.2; done
        rm /tmp/crash
        exit 17
    environment: {PRIVATE_TOKEN: qa-env-marker}
  debug:
    image: alpine:3.20
    profiles: [tools]
YAML

info "watching the application over gRPC"
(cd "${INTEGRATION_DIR}/.." && FLEET_APP_TEST_INSTANCE="${inst}" FLEET_APP_TEST_PROJECT="${project}" \
  go test -count=1 -timeout=5m -run '^TestApplicationView$' -v ./integration/tests)

# The last watch has left. Check inside the instance as well as the host.
deadline=$(( $(date +%s) + $(_scale_timeout 25) ))
while in_instance pgrep -f '^(/.*/)?fleet appview$' >/dev/null 2>&1; do
  [ "$(date +%s)" -lt "${deadline}" ] || fail "application helper outlived its last viewer"
  sleep 1
done
pass "application map, logs, actions and memory"
