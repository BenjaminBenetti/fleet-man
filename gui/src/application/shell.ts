import type { ShellTarget } from "./model";

/** PTY commands are argument lists. Only a structured target is saved in a
 * layout, never a command string supplied by an application. */
export function shellCommand(target: ShellTarget): string[] {
  if ("dockerId" in target) {
    const args = ["exec", "-it", "--", target.dockerId, "sh"];
    // Docker's CLI only looks at its configured endpoint. Match Fleet's
    // local fallbacks without putting a path or container ID in a script.
    switch (target.dockerSocket) {
      case "host": return ["docker", "--host=unix:///var/run/docker-host.sock", ...args];
      case "podman": return ["docker", "--host=unix:///run/podman/podman.sock", ...args];
      case "container-host":
        return ["sh", "-c", 'case "$CONTAINER_HOST" in unix:///*) exec docker --host="$CONTAINER_HOST" exec -it -- "$1" sh ;; *) exit 1 ;; esac', "sh", target.dockerId];
      case "home":
        return ["sh", "-c", 'exec docker --host="unix://$HOME/.docker/run/docker.sock" exec -it -- "$1" sh', "sh", target.dockerId];
      case "runtime":
      case "runtime-podman": {
        const file = target.dockerSocket === "runtime" ? "docker.sock" : "podman/podman.sock";
        const dir = 'case "$XDG_RUNTIME_DIR" in /*) dir=$XDG_RUNTIME_DIR ;; *) dir=/run/user/$(id -u) ;; esac';
        return ["sh", "-c", `${dir}; exec docker --host="unix://$dir/${file}" exec -it -- "$1" sh`, "sh", target.dockerId];
      }
      default: return ["docker", ...args];
    }
  }
  if ("podmanId" in target) return ["podman", "--remote=false", "exec", "-it", "--", target.podmanId, "sh"];
  return ["kubectl", `--context=${target.context}`, `--namespace=${target.namespace}`, "exec", "-it",
    `--container=${target.container}`, `pod/${target.pod}`, "--", "sh"];
}
