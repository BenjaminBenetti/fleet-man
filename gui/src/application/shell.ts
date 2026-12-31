import type { ShellTarget } from "./model";

/** PTY commands are argument lists. Only a structured target is saved in a
 * layout, never a command string supplied by an application. */
export function shellCommand(target: ShellTarget): string[] {
  if ("dockerId" in target) return ["docker", "exec", "-it", "--", target.dockerId, "sh"];
  if ("podmanId" in target) return ["podman", "--remote=false", "exec", "-it", "--", target.podmanId, "sh"];
  return ["kubectl", `--context=${target.context}`, `--namespace=${target.namespace}`, "exec", "-it",
    `--container=${target.container}`, `pod/${target.pod}`, "--", "sh"];
}
