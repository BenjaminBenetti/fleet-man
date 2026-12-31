// One in a crash loop runs for a moment, fails and is started again. What the
// panel says of it must not change with every turn: it counts as failing until
// it has kept running for a while.
import type { App, AppNode } from "../model";

/** How long it has to stay up after its last failure, in ms. */
export const SETTLED = 30_000;

export interface Fall { at: number; restarts?: number }

/** The application with those that only just came up again still failing.
 * `falls` is what was seen before; the next one comes back. `asked` are those
 * the user started himself: that is a new beginning. */
export function steady(app: App, now: number, falls: ReadonlyMap<string, Fall>, asked: ReadonlySet<string> = new Set()): { app: App; falls: ReadonlyMap<string, Fall> } {
  const next = new Map<string, Fall>();
  let changed = false;
  const nodes = app.nodes.map((n): AppNode => {
    const fall = falls.get(n.id);
    if (asked.has(n.id)) return n;
    if (n.status === "failing") { next.set(n.id, { at: now, restarts: n.restarts }); return n; }
    if (!fall || now - fall.at >= SETTLED || (n.status !== "running" && n.status !== "starting")) return n;
    next.set(n.id, fall);
    changed = true;
    const tries = n.restarts ?? fall.restarts;
    return { ...n, status: "failing", reason: `starting again${tries === undefined ? "" : `, try ${tries + 1}`}: it failed ${Math.max(1, Math.round((now - fall.at) / 1000))} s ago`, cause: tries === undefined ? "Starting again" : `Restarting, try ${tries + 1}` };
  });
  return { app: changed ? { ...app, nodes } : app, falls: next };
}
