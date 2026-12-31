/** The value that a share `p` (0..1) of all values does not exceed. */
export function percentile(values: readonly number[], p: number): number | undefined {
  if (!values.length) return undefined;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.max(0, Math.ceil(p * sorted.length) - 1))];
}

/** Round steps from 0 to at least `max`, about `count` of them. */
export function ticks(max: number, count = 4): number[] {
  if (!(max > 0) || !Number.isFinite(max)) return [0];
  const raw = max / count, power = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * power).find((s) => s >= raw * 0.999)!;
  const out: number[] = [];
  for (let i = 0; i === 0 || out[out.length - 1]! < max * 0.999; i++) out.push(Number((i * step).toPrecision(12)));
  return out;
}

/** What a node is asked for, over all lines to it. Percentiles of several lines
 * cannot be put together, so there are none. */
export function demand(edges: readonly { rps?: number; errors?: number }[]): { rps: number; errors: number } | undefined {
  const known = edges.filter((e) => e.rps !== undefined);
  if (!known.length) return undefined;
  const rps = known.reduce((sum, e) => sum + e.rps!, 0);
  return { rps, errors: rps ? known.reduce((sum, e) => sum + e.rps! * (e.errors ?? 0), 0) / rps : 0 };
}

/** The least and the most of a list of any length: Math.max(...list) ends in an error on a long one. */
export function bounds(values: Iterable<number>, low = Infinity, high = -Infinity): { low: number; high: number } {
  for (const v of values) { low = Math.min(low, v); high = Math.max(high, v); }
  return { low, high };
}

/** At most `most` of the calls, for a picture that many would only make black:
 * those that failed, the slowest, and evenly some of the rest. In the same order. */
export function sample<T extends { duration: number; error?: string }>(calls: readonly T[], most: number): readonly T[] {
  if (calls.length <= most) return calls;
  const failed = calls.filter((c) => c.error).slice(0, Math.floor(most / 2)), taken = new Set<T>(failed);
  for (const c of [...calls].sort((a, b) => b.duration - a.duration).slice(0, Math.floor(most / 5))) taken.add(c);
  const rest = calls.filter((c) => !taken.has(c)), step = rest.length / (most - taken.size);
  for (let i = 0; i < rest.length && taken.size < most; i += step) taken.add(rest[Math.floor(i)]!);
  return calls.filter((c) => taken.has(c));
}
