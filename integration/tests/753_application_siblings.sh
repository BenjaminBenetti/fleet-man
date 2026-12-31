#!/usr/bin/env bash
# itest: k8s
# Description: access through the gateway to Compose siblings or, only on request, other pods of the same namespace.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

itest_cleanup() {
  if [ -n "${gw:-}" ]; then
    kill "${gw}" 2>/dev/null || true
    wait "${gw}" 2>/dev/null || true
  fi
  if [ -n "${neighbor:-}" ]; then
    itest_k8s_kubectl delete pod,rolebinding,role,serviceaccount "${neighbor}" --ignore-not-found --wait=false >/dev/null 2>&1 || true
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

check_siblings() {
  local mode=$1 name=$2 session remote
  session="${HOME}/.fleet/gateway_session.json"
  for _ in $(seq 1 100); do [ ! -s "${session}" ] || break; sleep .2; done
  assert_file_exists "${session}"
  remote=$(sed -nE 's/.*"public_grpc_url"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' "${session}")
  [ -n "${remote}" ] || fail "missing gateway gRPC endpoint"
  (cd "${REPO_ROOT}" && FLEET_GATEWAY="${remote}" FLEET_TOKEN="$(cat "${HOME}/.fleet/mcp.token")" \
    FLEET_SIBLING_INSTANCE="${FIXTURE_REPO_NAME}/${mode}" FLEET_SIBLING_PROJECT="${name}" \
    go test -count=1 -timeout=3m -run '^TestApplicationSiblings$' -v ./integration/tests)
}

dir="${FIXTURE_REPO_DIR}/.devcontainer"

if itest_backend_is kubernetes; then
  # Fleet's deployment credentials can read the namespace. The instance
  # gets only a context that can list pods, with no logs or exec access.
  echo '{"image":"mcr.microsoft.com/devcontainers/base:debian-12","remoteUser":"vscode"}' >"${dir}/devcontainer.json"
  git -C "${FIXTURE_REPO_DIR}" commit -qm "fixture: no engine" -a
  fleet_up workspace
  in_instance() { "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/workspace" -- "$@"; }
  k() { itest_k8s_kubectl "$@"; }
  neighbor="av-prov-neighbor-${RANDOM}-$$"
  k create serviceaccount "${neighbor}"
  k create role "${neighbor}" --verb=list,watch --resource=pods
  k create rolebinding "${neighbor}" --role="${neighbor}" --serviceaccount="${FLEET_ITEST_NAMESPACE}:${neighbor}"
  k run "${neighbor}" --image=mcr.microsoft.com/devcontainers/base:debian-12 --restart=Never --port=8080 --grace-period=1 --command -- sh -c 'echo qa-env-marker; sleep 300'
  source "${INTEGRATION_DIR}/testdata/telemetry/kube.sh"
  application_context "${FLEET_ITEST_NAMESPACE}" "${neighbor}"
  k wait --for=condition=Ready "pod/${neighbor}" --timeout=120s
  check_siblings workspace "${neighbor}"
  pass "same-namespace pods require opt-in and respect the instance account over the gateway"
fi

for mode in joined host mounted restricted; do
  project="av-prov-${mode}-${RANDOM}-$$"
  image=docker:29-dind
  user=root
  network=bridge
  if [ "${mode}" = joined ]; then
    # Docker now mounts web's hostname file in dev, and lists all of
    # dev's network attachments under web instead.
    network=service:web
  fi
  if [ "${mode}" = restricted ]; then
    image=node:22-alpine
    user=node
  fi
  cat >"${dir}/devcontainer.json" <<JSON
{"dockerComposeFile":"compose.yaml","service":"dev","workspaceFolder":"/workspaces/${FIXTURE_REPO_NAME}","remoteUser":"${user}","overrideCommand":true}
JSON
  cat >"${dir}/compose.yaml" <<YAML
name: ${project}
services:
  web:
    image: node:22-alpine
    network_mode: bridge
    expose: ["8080"]
    container_name: ${project}-web
    command: ["node", "-e", "require('http').createServer((q,r)=>r.end('ok')).listen(8080,()=>console.log('av-prov-ready'))"]
    stop_grace_period: 1s
  dev:
    image: ${image}
    user: ${user}
    network_mode: ${network}
    command: ["sleep", "infinity"]
    depends_on: [web]
    volumes:
      - ..:/workspaces/${FIXTURE_REPO_NAME}
YAML
  if [ "${mode}" = mounted ] || [ "${mode}" = joined ]; then
    # No default socket. Check the route the panel needs for Docker exec.
    echo '      - /var/run/docker.sock:/var/run/docker-host.sock' >>"${dir}/compose.yaml"
  elif [ "${mode}" = restricted ]; then
    echo '      - /var/run/docker.sock:/var/run/docker.sock' >>"${dir}/compose.yaml"
  fi
  git -C "${FIXTURE_REPO_DIR}" add .devcontainer
  git -C "${FIXTURE_REPO_DIR}" commit -qm "fixture: ${mode}"
  fleet_up "${mode}"
  if [ "${mode}" = restricted ]; then
    "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/${mode}" -- sh -ec 'test "$(id -u)" != 0; ! command -v sudo; ! command -v docker; test ! -w /var/run/docker.sock'
  elif [ "${mode}" = mounted ] || [ "${mode}" = joined ]; then
    "${FLEET_BIN}" exec "${FIXTURE_REPO_NAME}/${mode}" -- docker --host=unix:///var/run/docker-host.sock exec -- "${project}-web" sh -c true
  fi
  # A matching project name alone must never grant access to another checkout.
  name=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "${project}-web")
  docker run -d --name "${project}-other" --label "com.docker.compose.project=${name}" \
    --label com.docker.compose.project.working_dir=/unrelated --label com.docker.compose.service=qa-env-marker \
    alpine:3.20 sleep 300 >/dev/null
  check_siblings "${mode}" "${name}"
  docker rm -f "${project}-other" >/dev/null
  "${FLEET_BIN}" destroy "${FIXTURE_REPO_NAME}"
  docker rm -f "${project}-web" >/dev/null 2>&1 || true
done
pass "scoped Compose siblings and remote control over the gateway"
