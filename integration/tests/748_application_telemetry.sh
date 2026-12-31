#!/usr/bin/env bash
# itest: k8s
# Description: telemetry starts on first open, survives daemon and Compose restarts, and hands off to a collector.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

project="av-tel-test-${RANDOM}-$$"
inst="${FIXTURE_REPO_NAME}/alpha"
in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
compose() { in_instance docker compose -p "${project}" "$@"; }
itest_cleanup() {
  if [ -n "${created:-}" ]; then
    compose down -t 1 --remove-orphans >/dev/null 2>&1 || true
  fi
}
itest_begin
fixture=fixture-dind
if itest_backend_is kubernetes; then
  # The sidecar is a private engine in a different PID namespace. The
  # trace and socket edges must be the same as with Docker in the instance.
  fixture=fixture-dood
fi
FIXTURE_SRC="${INTEGRATION_DIR}/${fixture}" setup_test
fleet_up alpha
deadline=$(( $(date +%s) + $(_scale_timeout 90) ))
until in_instance docker info >/dev/null 2>&1; do
  [ "$(date +%s)" -lt "${deadline}" ] || fail "nested Docker did not start"
  sleep 2
done
# fixture-dind doesn't install Compose. Use the QA host's Linux plugin.
if ! in_instance docker compose version >/dev/null 2>&1; then
  plugin=$(docker info --format '{{range .ClientInfo.Plugins}}{{if eq .Name "compose"}}{{.Path}}{{end}}{{end}}')
  [ -x "${plugin}" ] || fail "the QA host needs Docker Compose"
  in_instance sh -ec 'mkdir -p "$HOME/.docker/cli-plugins"
    cat > "$HOME/.docker/cli-plugins/docker-compose"
    chmod +x "$HOME/.docker/cli-plugins/docker-compose"' < "${plugin}"
fi
# No app registry or SDK downloads in the instance.
arch=$(in_instance docker version --format '{{.Server.Arch}}')
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)
tar -C "${TEST_SCRATCH_DIR}" -cf - fixture | in_instance docker import - "${project}:test"
in_instance sh -c 'cat >compose.yaml' <<YAML
name: ${project}
services:
  api:
    image: ${project}:test
    command: [/fixture, api]
    environment:
      OTEL_EXPORTER_OTLP_ENDPOINT: http://tester:qa-endpoint-secret@receiver:4318
      OTEL_EXPORTER_OTLP_HEADERS: api-key=qa-header-secret
  db:
    image: ${project}:test
    command: [/fixture, service]
  cache:
    image: ${project}:test
    command: [/fixture, service]
  receiver:
    image: ${project}:test
    command: [/fixture, collector]
    networks:
      default:
        ipv4_address: 10.199.253.222
networks:
  default:
    ipam:
      config:
        - subnet: 10.199.253.0/24
YAML
created=1
compose up -d api db cache

phase() {
  (cd "${REPO_ROOT}" && FLEET_TELEMETRY_TEST_INSTANCE="${inst}" FLEET_TELEMETRY_PROJECT="${project}" \
    FLEET_TELEMETRY_PHASE="$1" go test -count=1 -timeout=4m -run '^TestApplicationTelemetryLifecycle$' -v ./integration/tests)
}
restart_daemon() {
  itest_stop_daemons 30
  in_instance true # cold spawn, no viewer
}

phase first
restart_daemon
phase resumed
restart_daemon
phase off
[ -s "${HOME}/.fleet/fleet.log" ] || fail "missing or empty fleet.log"
if grep -qE 'qa-[a-z]+-secret|read order|order placed' "${HOME}/.fleet/fleet.log"; then
  fail "telemetry in fleet.log"
fi
pass "application telemetry, background collection and handover"
