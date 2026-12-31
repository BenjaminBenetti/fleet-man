#!/usr/bin/env bash
# itest: k8s
# Description: isolate maps and telemetry across two workspaces on one engine or two pod engines with identical Compose names.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

project="av-tel-shared-${RANDOM}-$$"
in_instance() {
  local name=$1
  shift
  "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/${name}" -- "$@"
}
itest_cleanup() {
  # The pod engines and their images leave with the instances.
  if itest_backend_is kubernetes; then return; fi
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
arch=$(in_instance alpha docker version --format '{{.Server.Arch}}')
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)
check_isolation() {
  (cd "${REPO_ROOT}" && FLEET_SHARED_TEST_FLEET="${FIXTURE_REPO_NAME}" FLEET_SHARED_TEST_PROJECT="${project}" \
    go test -count=1 -timeout=3m -run '^TestApplicationSharedEngine$' -v ./integration/tests)
}
if itest_backend_is kubernetes; then
  for name in alpha beta; do
    tar -C "${TEST_SCRATCH_DIR}" -cf - fixture | in_instance "${name}" docker import - "${project}:test"
    in_instance "${name}" sh -c 'cat >compose.yaml' <<YAML
name: ${project}
services:
  api:
    image: ${project}:test
    command: [/fixture, api, ${name}]
    environment: {OTEL_EXPORTER_OTLP_ENDPOINT: "http://receiver:4318"}
  db: {image: "${project}:test", command: [/fixture, service]}
  cache: {image: "${project}:test", command: [/fixture, service]}
YAML
    in_instance "${name}" docker compose up -d
  done
  check_isolation
  pass "same-named Compose containers, traces and logs stay in their own pod"
fi
self=$(itest_container_id alpha)
alpha_dir=$(itest_container_label "${self}" devcontainer.local_folder)
beta_dir=$(itest_container_label "$(itest_container_id beta)" devcontainer.local_folder)
[ -f "${alpha_dir}/.devcontainer/devcontainer.json" ] && [ -f "${beta_dir}/.devcontainer/devcontainer.json" ] &&
  [ "${alpha_dir}" != "${beta_dir}" ] || fail "expected two separate checkouts"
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
check_isolation
pass "shared project and network namespace isolation"
