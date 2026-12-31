#!/usr/bin/env bash
# itest: k8s
# Description: auto-start telemetry on a running instance and across daemon restarts. Query it over HTTP and through the instance MCP bridge, without a panel.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

itest_begin
fixture=fixture-dind
if itest_backend_is kubernetes; then
  fixture=fixture-dood # private Docker sidecar
fi
FIXTURE_SRC="${INTEGRATION_DIR}/${fixture}" setup_test
fleet_up alpha
inst="${FIXTURE_REPO_NAME}/alpha"
in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
target="\"fleet\":\"${FIXTURE_REPO_NAME}\",\"instance\":\"alpha\""
app() {
  local extra="${2:-}" out
  out=$(itest_mcp_call "fleet_app_$1" "{${target}${extra:+,${extra}}}" structuredContent)
  assert_contains "${out}" "untrusted data" "missing application text warning"
  assert_not_contains "${out}" "qa-trace-secret" "trace attribute leaked"
  assert_not_contains "${out}" "qa-console-secret" "console secret leaked"
  assert_not_contains "${out}" "qa-log-secret" "log secret leaked"
  printf '%s' "${out}"
}
setting() {
  itest_mcp_call fleet_settings "{\"fleet\":\"${FIXTURE_REPO_NAME}\"}" structuredContent.settings.auto_start_telemetry
}
toggle() {
  itest_mcp_call fleet_edit "{\"fleet\":\"${FIXTURE_REPO_NAME}\",\"settings\":{\"auto_start_telemetry\":$1,\"fleet_mcp\":true}}" \
    structuredContent.settings.auto_start_telemetry
}
assert_equals false "$(setting)" "collection should be opt-in"
assert_contains "$(app traces)" "auto_start_telemetry" "missing instructions for an unopened instance"

# No SDK, registry or Compose dependency in the instance. A real listener
# receives the exports. Each API call has a console line and an OTLP log.
deadline=$(( $(date +%s) + $(_scale_timeout 90) ))
until in_instance docker info >/dev/null 2>&1; do
  [ "$(date +%s)" -lt "${deadline}" ] || fail "private engine did not start"
  sleep 1
done
project="av-mcp-test-${RANDOM}-$$"
arch=$(in_instance docker version --format '{{.Server.Arch}}')
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -o "${TEST_SCRATCH_DIR}/fixture" ./integration/testdata/telemetry)
tar -C "${TEST_SCRATCH_DIR}" -cf - fixture | in_instance docker import - "${project}:test"
in_instance sh -ec '
  p=$1
  docker network create "$p"
  for name in db cache receiver; do
    mode=service
    if [ "$name" = receiver ]; then mode=collector; fi
    docker run -d --network "$p" --name "$p-$name" --network-alias "$name" "$p:test" /fixture "$mode"
  done
  docker run -d --network "$p" --name "$p-api" -e OTEL_EXPORTER_OTLP_ENDPOINT=http://receiver:4318 "$p:test" /fixture api
' sh "${project}"

# A history search must succeed before any client asks for a map.
await_traces() {
  local deadline traces
  deadline=$(( $(date +%s) + $(_scale_timeout 90) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    traces=$(app traces '"route":"read order","since":"last 5m","slowest":true,"limit":1')
    if [ -n "$(itest_json_field next_cursor <<<"${traces}")" ]; then
      itest_json_field traces.0.trace_id <<<"${traces}"
      return
    fi
    sleep 1
  done
  fail "auto-start did not collect traces: ${traces}"
}
assert_equals true "$(toggle true)" "could not enable auto-start on running instance"
assert_equals true "$(setting)" "auto-start setting was not saved"
id=$(await_traces)
trace=$(app trace "\"trace_id\":\"${id}\"")
node=$(itest_json_field spans.0.node <<<"${trace}")
assert_equals "read order" "$(itest_json_field spans.0.name <<<"${trace}")" "wrong trace"
assert_contains "${trace}" "••••••" "missing masked attribute"
map=$(app map '"wait":true')
assert_contains "${map}" "${node}" "trace node missing from the map"
assert_contains "${map}" '"rps":' "missing request rate"
assert_contains "$(app summary)" "total_traces" "summary did not see requests"
for _ in $(seq 1 30); do
  logs=$(app logs "\"nodes\":[\"${node}\"],\"trace_id\":\"${id}\"")
  if [ -n "$(itest_json_field lines.1.trace_id <<<"${logs}")" ]; then break; fi
  sleep 1
done
assert_contains "${logs}" "read order" "missing correlated OTLP log"
assert_contains "${logs}" "order placed" "missing correlated console line"

# The same daemon and trace ID through the in-instance agent's stdio server.
itest_control_test "${inst}" -S mcp.sock || fail "MCP bridge socket missing"
reply=$({
  printf '%s\n' \
    '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"itest","version":"1"}}}' \
    '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
    "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"fleet_app_trace\",\"arguments\":{${target},\"trace_id\":\"${id}\"}}}"
  sleep 3
} | in_instance /usr/bin/fleet mcp-bridge)
assert_contains "${reply}" "${id}" "bridge did not find the same trace"
assert_contains "${reply}" "read order" "bridge did not return the span"
assert_not_contains "${reply}" "qa-trace-secret" "secret through the bridge"

itest_stop_daemons 30
in_instance true
next=$(await_traces)
[ "${id}" != "${next}" ] || fail "expected new traces after restart"
assert_equals false "$(toggle false)" "could not disable auto-start"
for _ in $(seq 1 30); do
  paused=$(app trace "\"trace_id\":\"${next}\"")
  if [ "$(itest_json_field telemetry.state <<<"${paused}")" = not-started ]; then break; fi
  sleep 1
done
assert_contains "${paused}" "auto_start_telemetry" "collection did not pause"
assert_contains "${paused}" "read order" "disabling auto-start lost the history"
pass "telemetry from the host and the instance, without opening Application"
