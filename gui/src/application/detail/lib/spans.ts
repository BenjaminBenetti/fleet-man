// What the detail views work out from traces: the tree of a trace, calls that
// repeat, where its time went, the way it took over the map.
import type { App, AppEdge, Span, Trace } from "../../model";
import type { Highlight } from "../../shared/highlight";
import { ms } from "../../shared/words";

export interface SpanNode {
  span: Span;
  children: SpanNode[];
  /** Its caller is named but sent no span. */
  orphan?: boolean;
}

/** The spans of a trace under their callers, each level by its start. A span
 * whose caller is missing starts a tree of its own. */
export function spanTree(spans: readonly Span[]): SpanNode[] {
  const nodes = new Map<string, SpanNode>();
  for (const span of spans) if (!nodes.has(span.id)) nodes.set(span.id, { span, children: [] });
  const roots: SpanNode[] = [], turned = circles(nodes);
  for (const n of nodes.values()) {
    const parent = n.span.parent ? nodes.get(n.span.parent) : undefined;
    if (parent && !turned.has(n)) parent.children.push(n);
    else {
      if (n.span.parent) n.orphan = true;
      roots.push(n);
    }
  }
  const sort = (list: SpanNode[]) => list.sort((a, b) => a.span.start - b.span.start || b.span.duration - a.span.duration);
  sort(roots);
  for (const n of nodes.values()) sort(n.children);
  return roots;
}

/** Every span with its caller before it. No view calls itself for each level: a
 * trace can be thousands of calls deep. */
function inOrder(roots: readonly SpanNode[]): SpanNode[] {
  const out: SpanNode[] = [], left = [...roots].reverse();
  while (left.length) {
    const n = left.pop()!;
    out.push(n);
    for (let i = n.children.length - 1; i >= 0; i--) left.push(n.children[i]!);
  }
  return out;
}
/** The same the other way round: what was called comes first. */
const fromBelow = (roots: readonly SpanNode[]): SpanNode[] => inOrder(roots).reverse();

/** The spans at which a circle of callers is cut: broken data that would never end. */
function circles(nodes: ReadonlyMap<string, SpanNode>): Set<SpanNode> {
  const out = new Set<SpanNode>(), done = new Set<SpanNode>();
  for (const first of nodes.values()) {
    const way = new Set<SpanNode>();
    for (let at: SpanNode | undefined = first; at && !done.has(at); at = at.span.parent ? nodes.get(at.span.parent) : undefined) {
      if (way.has(at)) { out.add(at); break; }
      way.add(at);
    }
    for (const n of way) done.add(n);
  }
  return out;
}

/** Where a span's time was spent: a database sends no spans of its own, so its
 * caller's span is shown as its. */
export const seat = (s: Span): string => (s.kind === "client" && s.peer) || s.node;

/** So many calls of the same kind from one caller are one row. */
export const REPEATS = 3;

export type Row =
  | { type: "span"; key: string; depth: number; node: SpanNode; open: boolean }
  | { type: "repeat"; key: string; depth: number; nodes: SpanNode[]; open: boolean; start: number; end: number; total: number; errors: number };

/** The rows of a waterfall. `closed` holds the spans folded by the user,
 * `opened` the repeats shown one by one. */
export function waterfallRows(roots: readonly SpanNode[], closed: ReadonlySet<string> = new Set(), opened: ReadonlySet<string> = new Set()): Row[] {
  const rows: Row[] = [], shape = shapesOf(roots), left: { depth: number; node?: SpanNode; repeat?: Extract<Row, { type: "repeat" }> }[] = [];
  const level = (list: readonly SpanNode[], depth: number) => {
    const alike = new Map<number, SpanNode[]>(), next: typeof left = [];
    for (const n of list) {
      const same = alike.get(shape.get(n)!);
      if (same) same.push(n);
      else alike.set(shape.get(n)!, [n]);
    }
    for (const n of list) {
      const nodes = alike.get(shape.get(n)!)!;
      if (nodes.length < REPEATS) next.push({ depth, node: n });
      // A repeat stands where its first call was.
      else if (nodes[0] === n) next.push({ depth, repeat: repeatOf(nodes, depth, opened) });
    }
    left.push(...next.reverse());
  };
  level(roots, 0);
  while (left.length) {
    const { depth, node: n, repeat } = left.pop()!;
    if (repeat) {
      rows.push(repeat);
      if (repeat.open) for (let i = repeat.nodes.length - 1; i >= 0; i--) left.push({ depth: depth + 1, node: repeat.nodes[i]! });
    } else if (n) {
      const open = !closed.has(n.span.id);
      rows.push({ type: "span", key: n.span.id, depth, node: n, open });
      if (open) level(n.children, depth + 1);
    }
  }
  return rows;
}
function repeatOf(nodes: SpanNode[], depth: number, opened: ReadonlySet<string>): Extract<Row, { type: "repeat" }> {
  const key = `repeat:${nodes[0]!.span.id}`;
  let start = Infinity, end = 0, total = 0, errors = 0;
  for (const { span: s } of nodes) {
    start = Math.min(start, s.start); end = Math.max(end, s.start + s.duration); total += s.duration;
    if (s.error) errors++;
  }
  return { type: "repeat", key, depth, nodes, open: opened.has(key), start, end, total, errors };
}

const shapes = new WeakMap<readonly SpanNode[], ReadonlyMap<SpanNode, number>>();
/** A number for each call. Two have the same when they and all they led to have
 * the same names. Worked out once for a trace, from below. */
function shapesOf(roots: readonly SpanNode[]): ReadonlyMap<SpanNode, number> {
  const known = shapes.get(roots);
  if (known) return known;
  const out = new Map<SpanNode, number>(), numbers = new Map<string, number>();
  for (const n of fromBelow(roots)) {
    const key = JSON.stringify([n.span.node, n.span.peer, n.span.caller, n.span.kind, n.span.name, n.children.map((c) => out.get(c))]);
    let number = numbers.get(key);
    if (number === undefined) numbers.set(key, (number = numbers.size));
    out.set(n, number);
  }
  shapes.set(roots, out);
  return out;
}

/** What has to be opened for a span to have a row: its callers, and the repeats
 * that it or one of them is in. */
export function wayTo(roots: readonly SpanNode[], id: string): { callers: string[]; repeats: string[] } {
  const by = new Map<string, { node: SpanNode; from?: SpanNode }>(), callers: string[] = [], repeats: string[] = [], shape = shapesOf(roots);
  for (const node of roots) by.set(node.span.id, { node });
  for (const from of inOrder(roots)) for (const node of from.children) by.set(node.span.id, { node, from });
  for (let at = by.get(id); at; at = at.from && by.get(at.from.span.id)) {
    const n = at.node, alike = (at.from?.children ?? roots).filter((x) => shape.get(x) === shape.get(n));
    if (alike.length >= REPEATS) repeats.push(`repeat:${alike[0]!.span.id}`);
    if (at.from) callers.push(at.from.span.id);
  }
  return { callers, repeats };
}

/** The row that shows a span: itself, or the repeat it is folded into. */
export function rowOf(rows: readonly Row[], id: string): number {
  return rows.findIndex((r) => r.type === "span" ? r.key === id : !r.open && r.nodes.some((n) => n.span.id === id));
}

/** A span's own time, excluding the union of its children, including
 * overlapping work in the same service. */
export function selfTime(n: SpanNode): number {
  const from = n.span.start, to = from + n.span.duration;
  let covered = 0, reach = from;
  for (const c of n.children) {
    const start = Math.max(c.span.start, reach), end = Math.min(c.span.start + c.span.duration, to);
    if (end > start) { covered += end - start; reach = end; }
  }
  return Math.max(0, n.span.duration - covered);
}

/** The time each part of the application was busy itself, without waiting for
 * others; most first. Together it can be more than the trace took, because
 * parts work at the same time. */
export function timeSpent(roots: readonly SpanNode[]): { node: string; ms: number }[] {
  const by = new Map<string, number>();
  for (const n of inOrder(roots)) {
    const who = seat(n.span);
    by.set(who, (by.get(who) ?? 0) + selfTime(n));
  }
  return [...by].map(([node, ms]) => ({ node, ms })).sort((a, b) => b.ms - a.ms);
}

/** The span a failure began in: failed, and nothing below it did. */
export function origin(roots: readonly SpanNode[]): Span | undefined {
  let found: Span | undefined;
  const failed = new Set<SpanNode>();
  for (const n of fromBelow(roots)) {
    const below = n.children.some((c) => failed.has(c));
    if (n.span.error || below) failed.add(n);
    if (n.span.error && !below && (!found || n.span.start < found.start)) found = n.span;
  }
  return found;
}

/** The way of a trace over the map: where it went, how long that took, and
 * where it went wrong. */
export function tracePath(trace: Trace, app: App): Highlight {
  const edges = new Set<string>();
  const by = new Map(trace.spans.map((s) => [s.id, s]));
  const lines = new Map<string, Map<string, AppEdge>>();
  for (const e of app.edges) {
    let out = lines.get(e.from);
    if (!out) lines.set(e.from, out = new Map());
    out.set(e.to, e);
  }
  // A worker may be drawn as calling the queue it takes messages from.
  const between = (from: string, to: string) => lines.get(from)?.get(to) ?? lines.get(to)?.get(from);
  const totals = new Map<string, { count: number; duration: number }>();
  visitCalls(trace, by, (from, to, span) => {
    const edge = between(from, to);
    if (!edge) return;
    edges.add(edge.id);
    if (edge.from !== from) return;
    const total = totals.get(edge.id) ?? { count: 0, duration: 0 };
    total.count++;
    total.duration += span.duration;
    totals.set(edge.id, total);
  });
  const notes = Object.fromEntries([...totals].map(([id, total]) => [
    id, `${total.count > 1 ? `${total.count} × · ` : ""}${ms(total.duration)}`,
  ]));
  const first = origin(spanTree(trace.spans)), parent = first?.parent ? by.get(first.parent) : undefined;
  const edge = first?.peer ? between(first.node, first.peer)
    : first && parent && parent.node !== first.node ? between(parent.peer || parent.node, first.node) ?? between(parent.node, first.node)
    : first?.caller && !parent ? between(first.caller, first.node) : undefined;
  const wrong = edge && edges.has(edge.id) ? { edge: edge.id } : first && { node: first.node };
  return { nodes: parts(trace.spans, by), edges: [...edges], notes, ...(wrong && { wrong }) };
}

/** The daemon counts a matching client and server as one call. The client
 * measured its duration, but the server may be the only reporter of failure.
 * Walk the trace once per view, even for a route with many connections. */
function visitCalls(trace: Trace, by: ReadonlyMap<string, Span>, visit: (from: string, to: string, span: Span, error?: string) => void) {
  const failed = new Map<string, string>();
  for (const s of trace.spans) {
    if (!s.parent || !s.error) continue;
    const parent = by.get(s.parent);
    if (parent?.peer === s.node) failed.set(parent.id, s.error);
  }
  for (const s of trace.spans) {
    if (s.peer && s.peer !== s.node) visit(s.node, s.peer, s, s.error || failed.get(s.id));
    const parent = s.parent ? by.get(s.parent) : undefined;
    // A real parent can arrive on a later page, even on the same node.
    if (!parent && s.caller) visit(s.caller, s.node, s, s.error);
    if (!parent || parent.node === s.node || parent.peer === s.node) continue;
    // Producers can call a queue between the sender and its consumer.
    if (parent.kind === "producer" && parent.peer) visit(parent.peer, s.node, s, s.error);
    else if (!s.peer || s.kind === "server" || s.kind === "consumer") visit(parent.node, s.node, s, s.error);
  }
}

function parts(spans: readonly Span[], by: ReadonlyMap<string, Span>) {
  const nodes = new Set<string>(), seen = new Set<string>(), path: Span[] = [];
  // Starts often tie at millisecond resolution. The wire breaks ties by
  // span ID, so visit any as-yet unseen parents before their children.
  for (const step of [...spans].sort((a, b) => a.start - b.start)) {
    for (let s: Span | undefined = step; s && !seen.has(s.id); s = s.parent ? by.get(s.parent) : undefined) {
      seen.add(s.id);
      path.push(s);
    }
    while (path.length) {
      const s = path.pop()!;
      if (s.caller && (!s.parent || !by.has(s.parent))) nodes.add(s.caller);
      nodes.add(s.node);
      if (s.peer) nodes.add(s.peer);
    }
  }
  return [...nodes];
}

/** The parts a trace went through, in the order it reached them. */
export const touched = (trace: Trace): string[] => parts(trace.spans, new Map(trace.spans.map((s) => [s.id, s])));

/** Requests that came in from outside: the first call of a trace, answered by `node`. */
export const cameIn = (node: string, traces: readonly Trace[]): number => traces.reduce((n, t) => n + +t.spans.some((s) => !s.parent && !s.caller && s.node === node && s.kind === "server"), 0);

/** One call along a line of the map. */
export interface Call { trace: Trace; span: Span; time: number; duration: number; error?: string }

/** The calls along a line that were traced, newest first. */
export function callsOn(edge: AppEdge, traces: readonly Trace[]): Call[] {
  const calls: Call[] = [];
  for (const trace of traces) {
    const by = new Map(trace.spans.map((s) => [s.id, s]));
    visitCalls(trace, by, (from, to, span, error) => {
      if (from !== edge.from || to !== edge.to) return;
      calls.push({ trace, span, time: trace.time + span.start, duration: span.duration, ...(error ? { error } : {}) });
    });
  }
  return calls.sort((a, b) => b.time - a.time);
}
