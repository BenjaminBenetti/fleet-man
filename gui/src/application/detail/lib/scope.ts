import type { DetailActions } from "../context";
import type { AppNode } from "../../model";

/** The default follows the current node, or all readable containers in the
 * whole log. Choosing "all" explicitly includes containers that appear later. */
export type Scope = "all" | readonly string[];

export function logScope(available: readonly string[], node?: string, picked?: Scope): readonly string[] {
  if (picked === "all") return available;
  if (picked) {
    const have = new Set(available);
    const kept = picked.filter((id) => have.has(id));
    if (kept.length) return kept;
  }
  return node ? [node] : available;
}

/** The overview reads the last error only for a node that needs attention. */
export function previewLog(n: AppNode): boolean {
  return n.status === "failing" || n.status === "unhealthy" || n.status === "stopped";
}

/** Stable across stats updates and reordering. IDs can contain separators. */
export function subscription(ids: readonly string[], actions: DetailActions): string {
  return JSON.stringify(ids.filter((id) => actions.can?.(id, "logs")).sort());
}
