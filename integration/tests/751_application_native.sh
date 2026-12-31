#!/usr/bin/env bash
# itest: k8s
# Description: native listeners without Docker, and opt-in pod discovery with a namespace-only account.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

inst="${FIXTURE_REPO_NAME}/native"
in_instance() { "${FLEET_BIN}" exec "${inst}" -- "$@"; }
itest_cleanup() {
  if [ -n "${created:-}" ]; then
    _be_kubectl delete namespace "${ns}" --wait=false >/dev/null 2>&1 || true
  fi
}
itest_begin
setup_test
ns=""
if itest_backend_is kubernetes; then
  # No Docker feature means no fleet-docker sidecar in the pod.
  echo '{"image":"mcr.microsoft.com/devcontainers/base:debian-12","remoteUser":"vscode"}' >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json"
else
  # The helper and its commands must run as the workspace user.
  echo '{"image":"node:22-alpine","containerUser":"node","remoteUser":"node","capDrop":["ALL"]}' >"${FIXTURE_REPO_DIR}/.devcontainer/devcontainer.json"
fi
git -C "${FIXTURE_REPO_DIR}" commit -qm "fixture: no engine" -a
fleet_up native
in_instance sh -ec 'test "$(id -u)" != 0; test ! -S /var/run/docker.sock'
if itest_backend_is devcontainer; then
  in_instance sh -ec '! command -v sudo'
fi
(cd "${REPO_ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${TEST_SCRATCH_DIR}/listener" ./integration/testdata/telemetry)
in_instance sh -ec 'cat >/tmp/listener; chmod 700 /tmp/listener' <"${TEST_SCRATCH_DIR}/listener"
in_instance sh -ec '
  for i in $(seq 18000 18059); do
    GOMAXPROCS=1 nohup /tmp/listener native "$i" </dev/null >/dev/null 2>&1 &
  done'

if itest_backend_is kubernetes; then
  # Only a short-lived token for a new test namespace enters the instance.
  ns="av-prov-read-${RANDOM}-$$"
  _be_kubectl create namespace "${ns}"
  created=1
  k() { _be_kubectl -n "${ns}" "$@"; }
  k create serviceaccount reader
  k create role view --verb=get,list,watch --resource=pods,pods/log,services,deployments.apps,statefulsets.apps,daemonsets.apps,replicasets.apps,jobs.batch,cronjobs.batch
  k create rolebinding view --role=view --serviceaccount="${ns}:reader"
  k run av-prov-web --image=mcr.microsoft.com/devcontainers/base:debian-12 --restart=Never --command -- sh -c 'echo av-prov-ready; sleep 300'
  k wait --for=condition=Ready pod/av-prov-web --timeout=120s
  in_instance sh -ec 'mkdir -p "$HOME/.local/bin"; cat >"$HOME/.local/bin/kubectl"; chmod 700 "$HOME/.local/bin/kubectl"' <"$(command -v kubectl)"
  in_instance sh -ec 'umask 077; mkdir -p "$HOME/.kube"; cat >"$HOME/.kube/config"' <<YAML
apiVersion: v1
kind: Config
clusters:
- name: qa
  cluster:
    server: https://kubernetes.default.svc
    certificate-authority-data: $(k get configmap kube-root-ca.crt -o jsonpath='{.data.ca\.crt}' | base64 | tr -d '\n')
contexts:
- name: qa
  context: {cluster: qa, user: reader, namespace: ${ns}}
users:
- name: reader
  user:
    token: $(k create token reader --duration=10m)
YAML
fi
(cd "${REPO_ROOT}" && FLEET_NATIVE_TEST_INSTANCE="${inst}" FLEET_NATIVE_TEST_NAMESPACE="${ns}" \
  go test -count=1 -timeout=3m -run '^TestApplicationNative$' -v ./integration/tests)
pass "native listeners, scoped cluster and read-only logs"
