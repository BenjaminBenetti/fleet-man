#!/usr/bin/env bash
# itest: devcontainer-only: Compose devcontainers are refused on Kubernetes
# Description: Compose siblings over the gateway, with and without the host Docker socket.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

itest_cleanup() {
  if [ -n "${gw:-}" ]; then
    kill "${gw}" 2>/dev/null || true
    wait "${gw}" 2>/dev/null || true
  fi
  if [ -n "${project:-}" ]; then
    docker rm -f "${project}-web" "${project}-other" >/dev/null 2>&1 || true
  fi
}
itest_begin
setup_test

# Bind the gateway only to loopback. fleetd and the remote client use the
# gRPC endpoint. Keep its assigned URL and token out of the test log.
read -r public grpc < <(python3 - <<'PY'
import socket
a,b=socket.socket(),socket.socket()
for s in (a,b): s.bind(("127.0.0.1",0))
print(a.getsockname()[1], b.getsockname()[1])
PY
)
url="http://127.0.0.1:${grpc}"
"${FLEET_BIN}" gateway --public-url "http://127.0.0.1:${public}" --public-grpc-url "${url}" \
  --public-addr "127.0.0.1:${public}" --grpc-addr "127.0.0.1:${grpc}" >"${TEST_SCRATCH_DIR}/gateway.log" 2>&1 &
gw=$!
printf '{"remote_mcp_settings":{"fleet_enabled":true,"gateway_url":"%s"}}\n' "${url}" >"${HOME}/.fleet/config.json"
itest_config_written

dir="${FIXTURE_REPO_DIR}/.devcontainer"
for mode in host mounted; do
  project="av-prov-${mode}-${RANDOM}-$$"
  cat >"${dir}/devcontainer.json" <<JSON
{"dockerComposeFile":"compose.yaml","service":"dev","workspaceFolder":"/workspaces/${FIXTURE_REPO_NAME}","overrideCommand":true}
JSON
  cat >"${dir}/compose.yaml" <<YAML
name: ${project}
services:
  web:
    image: alpine:3.20
    network_mode: none
    container_name: ${project}-web
    command: ["sh", "-c", "echo av-prov-ready; exec sleep 300"]
    stop_grace_period: 1s
  dev:
    image: docker:29-dind
    network_mode: none
    command: ["sleep", "infinity"]
    depends_on: [web]
    volumes:
      - ..:/workspaces/${FIXTURE_REPO_NAME}
YAML
  if [ "${mode}" = mounted ]; then
    echo '      - /var/run/docker.sock:/var/run/docker.sock' >>"${dir}/compose.yaml"
  fi
  git -C "${FIXTURE_REPO_DIR}" add .devcontainer
  git -C "${FIXTURE_REPO_DIR}" commit -qm "fixture: ${mode}"
  fleet_up "${mode}"
  # A matching project name alone must never grant access to another checkout.
  name=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "${project}-web")
  docker run -d --name "${project}-other" --label "com.docker.compose.project=${name}" \
    --label com.docker.compose.project.working_dir=/unrelated --label com.docker.compose.service=qa-env-marker \
    alpine:3.20 sleep 300 >/dev/null
  session="${HOME}/.fleet/gateway_session.json"
  for _ in $(seq 1 100); do [ ! -s "${session}" ] || break; sleep .2; done
  assert_file_exists "${session}"
  remote=$(sed -nE 's/.*"public_grpc_url"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' "${session}")
  [ -n "${remote}" ] || fail "missing gateway gRPC endpoint"
  (cd "${REPO_ROOT}" && FLEET_GATEWAY="${remote}" FLEET_TOKEN="$(cat "${HOME}/.fleet/mcp.token")" \
    FLEET_SIBLING_INSTANCE="${FIXTURE_REPO_NAME}/${mode}" FLEET_SIBLING_PROJECT="${name}" \
    go test -count=1 -timeout=3m -run '^TestApplicationSiblings$' -v ./integration/tests)
  docker rm -f "${project}-other" >/dev/null
  "${FLEET_BIN}" destroy "${FIXTURE_REPO_NAME}"
  docker rm -f "${project}-web" >/dev/null 2>&1 || true
done
pass "scoped Compose siblings and remote control over the gateway"
