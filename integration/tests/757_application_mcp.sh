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
unopened=$(app traces)
assert_contains "${unopened}" "auto_start_telemetry" "missing instructions for an unopened instance"
assert_not_contains "${unopened}" "failed_traces" "unmeasured traffic has a failure count"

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
  local deadline traces cursor first next
  local search='"route":"read order","since":"last 5m","slowest":true,"limit":1'
  deadline=$(( $(date +%s) + $(_scale_timeout 90) ))
  while [ "$(date +%s)" -lt "${deadline}" ]; do
    traces=$(app traces "${search}")
    cursor=$(itest_json_field next_cursor <<<"${traces}")
    if [ -n "${cursor}" ]; then
      first=$(itest_json_field traces.0.trace_id <<<"${traces}")
      next=$(app traces "${search},\"cursor\":\"${cursor}\"")
      next=$(itest_json_field traces.0.trace_id <<<"${next}")
      [ -n "${next}" ] && [ "${next}" != "${first}" ] || fail "missing or repeated trace on page two"
      printf '%s' "${first}"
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
map=$(app map '"wait":true')
assert_contains "${map}" "${node}" "trace node missing from the map"
python3 -c '
import json, sys
edges = [e for e in json.load(sys.stdin)["connections"] if e["from"] == sys.argv[1] and e["source"] == "traces"]
assert len(edges) == 1 and edges[0]["rps"] > 0, "expected a measured API to DB edge"
e = edges[0]
assert e["error_rate"] == 0 and e["p50_ms"] == e["p95_ms"] == 12, "wrong fixture call statistics"
' "${node}" <<<"${map}"
summary=$(app summary)
assert_equals 0 "$(itest_json_field failed_traces <<<"${summary}")" "unexpected failure count"
assert_equals "$(itest_json_field total_traces <<<"${summary}")" "$(itest_json_field requests.0.total <<<"${summary}")" "wrong route count"
for _ in $(seq 1 30); do
  logs=$(app logs "\"nodes\":[\"${node}\"],\"trace_id\":\"${id}\"")
  if [ -n "$(itest_json_field lines.1.trace_id <<<"${logs}")" ]; then break; fi
  sleep 1
done
assert_contains "${logs}" "read order password=qa-log-secret" "changed correlated OTLP log"
assert_contains "${logs}" "order placed trace_id=${id} token=qa-console-secret" "changed correlated console line"

# Comparisons use all matching requests, even on a one-row failure page.
in_instance docker exec "${project}-api" /fixture compare
for _ in $(seq 1 30); do
  summary=$(app summary '"route":"checkout"')
  if [ "$(itest_json_field total_traces <<<"${summary}")" = 20 ]; then break; fi
  sleep 1
done
assert_equals 5 "$(itest_json_field failed_traces <<<"${summary}")" "wrong checkout failure count"
assert_contains "${summary}" "correlations" "missing evidence qualification"
differences=$(itest_json_field requests.0.differences <<<"${summary}")

# The same daemon and trace ID through the in-instance agent's stdio server.
itest_control_test "${inst}" -S mcp.sock || fail "MCP bridge socket missing"
# The bridge drains outstanding requests on EOF.
reply=$(
  printf '%s\n' \
    '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"itest","version":"1"}}}' \
    '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
    "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"fleet_app_trace\",\"arguments\":{${target},\"trace_id\":\"${id}\"}}}" \
    "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"fleet_app_traces\",\"arguments\":{${target},\"route\":\"checkout\",\"limit\":1,\"errors_only\":true}}}" |
    in_instance /usr/bin/fleet mcp-bridge
)
python3 -c '
import json, sys
replies = {r["id"]:r["result"] for r in map(json.loads, sys.stdin) if r.get("id") in (2, 3)}
for result in replies.values():
    assert json.loads(result["content"][0]["text"]) == result["structuredContent"], "inconsistent bridge copies"
trace = replies[2]["structuredContent"]
assert trace["trace_id"] == sys.argv[1] and trace["spans"][0]["name"] == "read order"
assert {l["text"] for l in trace["trace_logs"]} == {
    "read order password=qa-log-secret", "order placed trace_id="+sys.argv[1]+" token=qa-console-secret"
}, "changed correlated logs"
attrs = trace["spans"][0]["attributes"]
assert attrs == json.loads(sys.argv[3])["spans"][0]["attributes"], "host and instance span attributes disagree"
assert attrs["password"] == "qa-span-secret" and attrs["authorization"] == "qa-trace-secret"
assert attrs["url.full"] == "http://tester:qa-url-secret@db:8080/Orders?id=123&token=AbC#total"
assert attrs["db.statement"] == "SELECT * FROM users WHERE password = \x27qa-sql-secret\x27 AND id = 123"
assert attrs["process.env.REGION"] == "qa-trace-secret"
assert json.loads(attrs["http.request"]) == {"headers": "qa-app-header-secret"}
page = replies[3]["structuredContent"]
assert len(page["traces"]) == 1 and page["matching_traces"] == 5 and page["next_cursor"]
diff = page["comparisons"][0]["differences"]
assert diff == json.loads(sys.argv[2]), "summary and bridge evidence disagree"
assert "correlations" in page["notice"]
failed, slow = diff
assert (failed["outcome"], failed["attribute"], failed["value"]) == ("failed", "region", "EU")
assert (slow["outcome"], slow["attribute"], slow["value"], slow["slow_at_ms"]) == ("slow", "cache.hit", "false", 730)
for d, others in ((failed, 15), (slow, 10)):
    assert (d["affected"], d["total"], d["others_affected"], d["others_total"]) == (5, 5, 0, others)
    assert int(d["affected_trace_id"], 16) % 4 == (1 if d == failed else 2)
    assert int(d["other_trace_id"], 16) % 4 in ((0, 2, 3) if d == failed else (0, 3))
' "${id}" "${differences}" "${trace}" <<<"${reply}"

[ -s "${HOME}/.fleet/fleet.log" ] || fail "missing daemon log"
if grep -qE 'qa-[a-z-]+-secret|read order|order placed' "${HOME}/.fleet/fleet.log"; then
  fail "application text in daemon log"
fi

itest_stop_daemons 30
in_instance true
next=$(await_traces)
[ "${id}" != "${next}" ] || fail "expected new traces after restart"
assert_equals true "$(itest_mcp_call fleet_app_trace "{${target},\"trace_id\":\"${id}\"}" isError)" "old trace survived restart"
assert_equals false "$(toggle false)" "could not disable auto-start"
for _ in $(seq 1 30); do
  paused=$(app trace "\"trace_id\":\"${next}\"")
  if [ "$(itest_json_field telemetry.state <<<"${paused}")" = not-started ]; then break; fi
  sleep 1
done
assert_contains "${paused}" "auto_start_telemetry" "collection did not pause"
assert_contains "${paused}" "read order" "disabling auto-start lost the history"
pass "telemetry from the host and the instance, without opening Application"
