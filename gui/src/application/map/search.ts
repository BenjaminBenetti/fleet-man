// What a search on the map or in the list finds.
import { STATE, stateOf, whatIs } from "../shared/words";
import type { App, AppNode } from "../model";

const says = (n: AppNode, group = "") => [n.name, whatIs(n), STATE[stateOf(n)].word, n.reason, n.cause, n.image, group, ...(n.ports ?? [])].join(" ").toLowerCase();

/** The containers a search finds, those with the words in their name first.
 * Undefined while nothing is searched for. */
export function search(app: App, query: string): AppNode[] | undefined {
  const words = query.trim().toLowerCase();
  if (!words) return undefined;
  const groups = new Map(app.groups.map((g) => [g.id, g.name])), all = app.nodes.filter((n) => says(n, groups.get(n.group ?? "")).includes(words));
  const named = (n: AppNode) => (n.name.toLowerCase().startsWith(words) ? 0 : n.name.toLowerCase().includes(words) ? 1 : 2);
  return all.map((n, i) => ({ n, i })).sort((a, b) => named(a.n) - named(b.n) || a.i - b.i).map((x) => x.n);
}
