import type { AppEdge } from "../model";

type Measures = Pick<AppEdge, "rps" | "errors">;

/** Traced calls into a node or along a shared line, weighted by rate.
 * A missing failure share isn't evidence of success. Percentiles of
 * several lines can't be combined. */
export function demand(edges: readonly (Measures & Partial<Pick<AppEdge, "source" | "plumbing">>)[]): Measures | undefined {
  const known = edges.filter((e) => !e.plumbing && (!e.source || e.source === "traces") && (e.rps !== undefined || e.errors !== undefined));
  if (!known.length) return;
  if (known.length === 1) {
    const { rps, errors } = known[0]!;
    return { rps, errors };
  }
  let rps = 0, failed = 0, complete = true;
  for (const edge of known) {
    if (edge.rps === undefined) return;
    rps += edge.rps;
    if (edge.errors !== undefined) failed += edge.rps * edge.errors;
    else if (edge.rps) complete = false;
  }
  return complete && rps > 0 ? { rps, errors: failed / rps } : { rps };
}
