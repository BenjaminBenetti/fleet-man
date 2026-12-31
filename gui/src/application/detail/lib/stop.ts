import type { AppEdge, AppNode } from "../../model";
import { short } from "../../shared/words";

/** An open socket might be idle. Warn about active callers only when the
 * daemon measured calls, and keep the Compose or scale warning separate. */
export function stopMessage(n: AppNode, edges: readonly AppEdge[], name: (id: string) => string, workload: boolean): string {
  const live = new Set<string>(), declared = new Set<string>();
  for (const edge of edges) {
    if (edge.to !== n.id || edge.plumbing || edge.from === n.id) continue;
    if (edge.source === "traces" && (edge.rps ?? 0) > 0) live.add(edge.from);
    if (edge.source === "declared") declared.add(edge.from);
  }
  const by = [...live].map(name);
  const dependents = [...declared].filter((id) => !live.has(id)).map(name);
  const warning = by.length ? `${short(by)} ${by.length > 1 ? "call" : "calls"} it, and ${by.length > 1 ? "their" : "its"} calls will fail. ` : "";
  const effect = workload ? "This will scale the workload to zero pods. Start restores the previous replica count."
    : dependents.length ? `${short(dependents)} ${dependents.length > 1 ? "depend" : "depends"} on ${n.name} in Compose.`
    : by.length ? "It can be started again from here." : "This will stop the container.";
  return warning + effect;
}
