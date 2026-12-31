#!/usr/bin/env bash
# itest: devcontainer-only: two workspaces using the same host Docker socket
# Description: keep telemetry from a second Compose project out of the map and history, even when it shares the first sender's namespace.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

project="av-tel-shared-${RANDOM}-$$"
in_instance() {
  local name=$1
  shift
  "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/${name}" -- "$@"
}
itest_cleanup() {
  if [ -n "${created:-}" ]; then
    in_instance beta docker compose -p "${project}-other" down -t 0 --remove-orphans >/dev/null 2>&1 || true
    docker network disconnect "${project}_default" "${self}" >/dev/null 2>&1 || true
    in_instance alpha docker compose -p "${project}" down -t 0 --remove-orphans >/dev/null 2>&1 || true
  fi
  docker image rm "${project}:test" >/dev/null 2>&1 || true
}
itest_begin
FIXTURE_SRC="${INTEGRATION_DIR}/fixture-dood" setup_test
fleet_up alpha
fleet_up beta
self=$(itest_container_id alpha)
alpha_dir=$(itest_container_label "${self}" devcontainer.local_folder)
beta_dir=$(itest_container_label "$(itest_container_id beta)" devcontainer.local_folder)
[ -f "${alpha_dir}/.devcontainer/devcontainer.json" ] && [ -f "${beta_dir}/.devcontainer/devcontainer.json" ] &&
  [ "${alpha_dir}" != "${beta_dir}" ] || fail "expected two separate checkouts"
arch=$(docker version --format '{{.Server.Arch}}')
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)
tar -C "${TEST_SCRATCH_DIR}" -cf - fixture | docker import - "${project}:test"

# Both workspaces have the same in-container path. Bind one file from
# each actual checkout on api only. The other services of the same
# Compose project have no binds of their own.
# Different URL prefixes let the real collector attest to each sender.
in_instance alpha sh -c 'cat >compose.yaml' <<YAML
name: ${project}
x-app: &app
  image: ${project}:test
services:
  api:
    <<: *app
    volumes: ["${alpha_dir}/compose.yaml:/workspace.yaml:ro"]
    command: [/fixture, api]
    environment: {OTEL_EXPORTER_OTLP_ENDPOINT: "http://receiver:4318/alpha"}
  db: {<<: *app, command: [/fixture, service]}
  cache: {<<: *app, command: [/fixture, service]}
  receiver: {<<: *app, command: [/fixture, collector]}
networks:
  default: {internal: true}
YAML
created=1
in_instance alpha docker compose up -d api db cache
docker network connect "${project}_default" "${self}"
api=$(in_instance alpha docker compose ps -q api)
in_instance beta sh -c 'cat >compose.yaml' <<YAML
name: ${project}-other
x-app: &app
  image: ${project}:test
services:
  api:
    <<: *app
    volumes: ["${beta_dir}/compose.yaml:/workspace.yaml:ro"]
    command: [/fixture, api]
    networks: [default, shared]
    environment: {OTEL_EXPORTER_OTLP_ENDPOINT: "http://receiver:4318/beta"}
  db: {<<: *app, command: [/fixture, service]}
  cache: {<<: *app, command: [/fixture, service]}
networks:
  default: {internal: true}
  shared: {external: true, name: ${project}_default}
YAML
in_instance beta sh -c 'cat >joined.yaml' <<YAML
name: ${project}-other
services:
  api:
    image: ${project}:test
    command: [/fixture, api]
    volumes: ["${beta_dir}/joined.yaml:/workspace.yaml:ro"]
    network_mode: container:${api}
    environment: {OTEL_EXPORTER_OTLP_ENDPOINT: "http://receiver:4318/joined"}
YAML
(cd "${REPO_ROOT}" && FLEET_SHARED_TEST_FLEET="${FIXTURE_REPO_NAME}" FLEET_SHARED_TEST_PROJECT="${project}" \
  go test -count=1 -timeout=3m -run '^TestApplicationSharedEngine$' -v ./integration/tests)
pass "shared project and network namespace isolation"
