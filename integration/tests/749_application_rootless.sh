#!/usr/bin/env bash
# itest: devcontainer-only: nested rootless engines need a privileged devcontainer with subuid mappings
# Description: view an unprivileged workspace, its rootless Docker or Podman services and collector handover.
set -euo pipefail
source "$(dirname "$0")/../common.sh"
itest_begin
setup_test
project="av-prov-test-${RANDOM}-$$"
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)

in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
for engine in podman docker; do
  inst="${FIXTURE_REPO_NAME}/${engine}"
  cli=("${engine}")
  if [ "${engine}" = podman ]; then
    cat >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json" <<'JSON'
{"image":"quay.io/podman/stable:latest","remoteUser":"podman","privileged":true,
 "containerEnv":{"XDG_RUNTIME_DIR":"/tmp/av-prov-runtime"}}
JSON
  else
    # Only the fixture commands know the endpoint. Fleet must discover
    # the rootless socket and route Shell to it too.
    cli+=(--host=unix:///run/user/1000/docker.sock)
    cat >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json" <<'JSON'
{"image":"docker:29-dind-rootless","remoteUser":"rootless","privileged":true,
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
  deadline=$(( $(date +%s) + $(_scale_timeout 60) ))
  until in_instance "${cli[@]}" info >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "${deadline}" ] || fail "rootless ${engine} did not start"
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
    FLEET_TELEMETRY_PHASE=rootless FLEET_TELEMETRY_ENGINE="${engine}" \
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
pass "rootless engine capture, handover and cleanup"
