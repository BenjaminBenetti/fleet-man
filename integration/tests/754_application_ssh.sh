#!/usr/bin/env bash
# itest: no-docker
# itest: k8s
# Description: Armada SSH to a second user's fleetd, then a Codespaces SSH stand-in with no sudo or Docker.
set -euo pipefail
source "$(dirname "$0")/../common.sh"

user="av-prov-ssh-$$"
itest_cleanup() {
  if [ -n "${tmp:-}" ] && [ -s "${tmp}/sshd.pid" ]; then
    sudo kill "$(cat "${tmp}/sshd.pid")" 2>/dev/null || true
  fi
  if [ -n "${created:-}" ]; then
    sudo pkill -u "${user}" || true
    for _ in $(seq 1 50); do pgrep -u "${user}" >/dev/null || break; sleep .1; done
    sudo pkill -KILL -u "${user}" || true
    sudo userdel -r "${user}" >/dev/null 2>&1 || true
  fi
  [ -z "${tmp:-}" ] || rm -rf "${tmp}"
}
itest_begin
[ "$(uname -s)" = Linux ] && [ -x /usr/sbin/sshd ] && sudo -n true 2>/dev/null || pass "requires Linux QA with sshd and sudo"

# An sshd with only our host key, test account and test key, on loopback.
tmp=$(mktemp -d)
chmod 755 "${tmp}"
sudo useradd -m -s /bin/sh -p '*' "${user}"
created=1
remote() { sudo -H -u "${user}" "$@"; }
home=$(getent passwd "${user}" | cut -d: -f6)
port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
ssh_port=$(port)
ssh-keygen -q -t ed25519 -N '' -f "${tmp}/host"
ssh-keygen -q -t ed25519 -N '' -f "${tmp}/client"
remote mkdir -m 700 "${home}/.ssh"
sudo install -m 0600 -o "${user}" "${tmp}/client.pub" "${home}/.ssh/authorized_keys"
sudo mkdir -p /run/sshd
sudo /usr/sbin/sshd -f /dev/null -h "${tmp}/host" -p "${ssh_port}" \
  -o ListenAddress=127.0.0.1 -o PidFile="${tmp}/sshd.pid" -o AllowUsers="${user}" \
  -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -o AllowTcpForwarding=yes \
  -o SetEnv="DOCKER_HOST=unix:///tmp/${user}/missing.sock"
printf '[127.0.0.1]:%s %s\n' "${ssh_port}" "$(cut -d' ' -f1,2 "${tmp}/host.pub")" >"${tmp}/known_hosts"

# Both ssh paths use this private configuration. No real account or gh.
wd="${home}/.fleet/workspaces/av-prov-ssh/test/av-prov-ssh"
remote mkdir -p "${wd}" "${home}/.local/bin"
sudo install -m 0600 -o "${user}" "${tmp}/client" "${home}/client"
cat >"${tmp}/config" <<CONFIG
Host *
  IdentityFile ${tmp}/client
  IdentitiesOnly yes
  IdentityAgent none
  GlobalKnownHostsFile /dev/null
  UserKnownHostsFile ${tmp}/known_hosts
  StrictHostKeyChecking yes
CONFIG
{
  printf 'Host cs.av-prov-standin.local\n  HostName 127.0.0.1\n  Port %s\n  User %s\n' "${ssh_port}" "${user}"
  sed "s@${tmp}/client@${home}/client@" "${tmp}/config"
} | remote tee "${wd}/../ssh-config" >/dev/null
cat >"${tmp}/ssh" <<WRAPPER
#!/bin/sh
exec $(command -v ssh) -F '${tmp}/config' "\$@"
WRAPPER
chmod 755 "${tmp}/ssh"
remote tee "${home}/.local/bin/gh" >/dev/null <<'GH'
#!/bin/sh
[ "$1 $2 $3 $4" = "codespace view -c av-prov-standin" ] || exit 1
echo '{"name":"av-prov-standin","displayName":"test","state":"Available"}'
GH
remote chmod 755 "${home}/.local/bin/gh"
remote tee "${home}/.fleet/state.json" >/dev/null <<STATE
{"fleets":{"av-prov-ssh":{"name":"av-prov-ssh","remote":"${wd}","instances":[{
  "name":"test","workspace_dir":"${wd}","container_id":"av-prov-standin",
  "created_at":"$(date -u +%FT%TZ)","status":"running","backend":"codespaces"
}]}}}
STATE
echo '{"remote_mcp_settings":{"fleet_enabled":true,"fleet_mode":"ssh"}}' | remote tee "${home}/.fleet/config.json" >/dev/null
sudo install -m 0755 -o "${user}" "${FLEET_BIN}" "${home}/.local/bin/fleet"
(cd "${REPO_ROOT}" && go build -o "${tmp}/listener" ./integration/testdata/telemetry && go test -c -o "${tmp}/check" ./integration/tests)
listener=$(port)
remote "${tmp}/listener" native "${listener}" </dev/null >"${tmp}/listener.log" 2>&1 &
remote env -u SSH_AUTH_SOCK -u GH_TOKEN -u GITHUB_TOKEN PATH="${home}/.local/bin:/usr/bin:/bin" \
  "${home}/.local/bin/fleet" ls >/dev/null

# The Kubernetes setup can start a local daemon. Build the client first
# so Fleet's dev binary mtime check keeps that daemon.
export PATH="${tmp}:${PATH}"
setup_test
"${FLEET_BIN}" ls >/dev/null
FLEET_SSH="ssh://${user}@127.0.0.1:${ssh_port}" FLEET_APP_SSH_LISTENER="${listener}" \
  "${tmp}/check" -test.run '^TestApplicationSSH$' -test.v -test.timeout=2m
pass "Armada tunnel and Codespaces SSH stand-in"
