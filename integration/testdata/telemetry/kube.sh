# shellcheck shell=bash
# The caller supplies in_instance and a namespaced kubectl (k). Only the
# fixture's short-lived account token enters the workspace.
application_context() {
  local ns=$1 account=$2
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
    token: $(k create token "${account}" --duration=10m)
YAML
}
