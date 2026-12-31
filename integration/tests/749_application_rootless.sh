#!/usr/bin/env bash
# itest: k8s
# Description: capture, forward a private port and hand over to a collector as the workspace user, with rootless Docker and Podman or the pod's Docker sidecar.
set -euo pipefail
source "$(dirname "$0")/../common.sh"
itest_begin
engines=(podman docker)
phase=rootless
if itest_backend_is kubernetes; then
  FIXTURE_SRC="${INTEGRATION_DIR}/fixture-dood"
  engines=(docker)
  phase=sidecar
fi
setup_test
project="av-prov-test-${RANDOM}-$$"
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)

in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
start_rootless() {
  # Both images map their user's own UID, 1000, for the engine. A host user
  # with another one (1001 on GitHub's runners) must not change it.
  if [ "${engine}" = podman ]; then
    cat >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json" <<'JSON'
{"image":"quay.io/podman/stable:latest","remoteUser":"podman","privileged":true,"updateRemoteUserUID":false,
 "containerEnv":{"XDG_RUNTIME_DIR":"/tmp/av-prov-runtime"}}
JSON
  else
    # Only the fixture commands know the endpoint. Fleet must discover
    # the rootless socket and route Shell to it too.
    cli+=(--host=unix:///run/user/1000/docker.sock)
    cat >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json" <<'JSON'
{"image":"docker:29-dind-rootless","remoteUser":"rootless","privileged":true,"updateRemoteUserUID":false,
 "containerEnv":{"XDG_RUNTIME_DIR":"/run/user/1000","DOCKER_HOST":"","DOCKER_TLS_CERTDIR":""}}
JSON
  fi
  git -C "${FIXTURE_REPO_DIR}" commit -qm "fixture: ${engine}" -a
  fleet_up "${engine}"
  in_instance sh -ec '
    test "$(id -u)" != 0
    umask 077
    mkdir -p "$XDG_RUNTIME_DIR"
    if [ "$1" = docker ]; then
      test -z "$DOCKER_HOST"
      nohup dockerd-entrypoint.sh dockerd --host="unix://$XDG_RUNTIME_DIR/docker.sock" </dev/null >/tmp/engine.log 2>&1 &
    else
      # Podman works without a service. No API socket or systemd here.
      test ! -S "$XDG_RUNTIME_DIR/podman/podman.sock"
    fi
  ' sh "${engine}"
}

for engine in "${engines[@]}"; do
  inst="${FIXTURE_REPO_NAME}/${engine}"
  cli=("${engine}")
  if [ "${phase}" = sidecar ]; then
    # Use the feature's socket and group membership as supplied by Fleet.
    fleet_up "${engine}"
    in_instance sh -ec 'test "$(id -u)" != 0; test -w /opt/fleet/docker/docker.sock'
  else
    start_rootless
  fi
  deadline=$(( $(date +%s) + $(_scale_timeout 60) ))
  until in_instance "${cli[@]}" info >/dev/null 2>&1; do
    if [ "$(date +%s)" -ge "${deadline}" ]; then
      in_instance "${cli[@]}" info 2>&1 | tail -n 20 >&2 || true
      in_instance sh -c 'tail -n 20 /tmp/engine.log 2>/dev/null' >&2 || true
      fail "${phase} ${engine} did not start. An Ubuntu host may need: sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0"
    fi
    sleep 1
  done
  tar -C "${TEST_SCRATCH_DIR}" -cf - fixture | in_instance "${cli[@]}" import - "${project}:test"
  in_instance "${cli[@]}" network create "${project}"
  for name in db cache api; do
    role=service
    if [ "${name}" = api ]; then role=api; fi
    in_instance "${cli[@]}" run -d --network "${project}" --network-alias "${name}" --expose 8080 \
      --name "${project}-${name}" --label "com.docker.compose.project=${project}" --label "com.docker.compose.service=${name}" \
      -e OTEL_EXPORTER_OTLP_ENDPOINT=http://receiver:4318 "${project}:test" /fixture "${role}"
  done
  (cd "${REPO_ROOT}" && FLEET_TELEMETRY_TEST_INSTANCE="${inst}" FLEET_TELEMETRY_PROJECT="${project}" \
    FLEET_TELEMETRY_PHASE="${phase}" FLEET_TELEMETRY_ENGINE="${engine}" \
    go test -count=1 -timeout=4m -run '^TestApplicationTelemetryLifecycle$' -v ./integration/tests)
  if [ "${engine}" = podman ]; then
    # With collection off and the viewer gone the temporary API must
    # leave with the helper. The user's containers must stay up.
    deadline=$(( $(date +%s) + $(_scale_timeout 25) ))
    until in_instance sh -ec 'set -- /tmp/fleet-app-podman-*; test ! -e "$1"'; do
      [ "$(date +%s)" -lt "${deadline}" ] || fail "Podman service left behind"
      sleep 1
    done
    in_instance podman ps --format '{{.Names}}' | grep -Fx "${project}-api"
  fi
done
pass "${phase} engine capture, forwarding, handover and cleanup"
