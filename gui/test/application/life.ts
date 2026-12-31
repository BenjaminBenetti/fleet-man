// A made-up instance that lives: the same second by second on every run. It
// stands in for the daemon and is not part of the product.
import { origin, spanTree } from "../../src/application/detail/lib/spans";
import type { App, AppEdge, AppNode, Kind, LogLine, Sources, Trace } from "../../src/application/model";
import type { Situation } from "../../src/application/panel/situation";
import { isUp, stateOf } from "../../src/application/shared/words";
import { past, requested, said, speaks } from "./sayings";
import { APP, liveLine, liveTrace, LOGS, NOW, TRACES } from "./shop";

export interface Life {
  app: App;
  logs: readonly LogLine[];
  traces: readonly Trace[];
  sources: Sources;
  now: number;
  situation?: Situation;
  lost?: number;
  waiting?: boolean;
  trying?: boolean;
  to?: string;
  busy?: Readonly<Record<string, string>>;
  corrected?: ReadonlySet<string>;
  tick: number;
  /** The application at rest: traffic moves around these numbers. */
  base: App;
  /** How everything was in the beginning; a restart ends there again. */
  home: ReadonlyMap<string, AppNode>;
  /** Talks and calls like the shop, or in general terms. */
  shop: boolean;
  requests: number;
  /** What the waiting for telemetry will show. */
  hidden?: App;
  due: readonly { at: number; run: Step }[];
}
type Step = (l: Life) => Life;

export interface Start { app?: App; sources: Sources; situation?: Situation; shop?: boolean; hidden?: App; to?: string; lost?: number; traces?: boolean; due?: Life["due"]; waiting?: boolean }
export function begin({ app = { groups: [], nodes: [], edges: [] }, sources, situation, shop = false, hidden, to, lost, traces = !hidden, due = [], waiting }: Start): Life {
  const ids = new Set(app.nodes.map((n) => n.id));
  const all = Array.from({ length: 24 }, (_, i) => requested(app, i, NOW - i * 21_000 - 1500)).filter((t) => !!t);
  return {
    app, base: app, home: new Map([...(hidden ?? app).nodes, ...app.nodes].map((n) => [n.id, n])), shop, sources, situation, hidden, to, lost, due, waiting, tick: 0, requests: 0, now: NOW, busy: {}, corrected: new Set(),
    traces: shop ? (traces ? TRACES : []) : all, logs: shop ? LOGS.filter((l) => ids.has(l.node)).map((l) => (traces ? l : { ...l, traceId: undefined })) : past(app, NOW),
  };
}

// ---- one second -----------------------------------------------------------------------

const KEEP = { logs: 3000, traces: 200 };

/** One second later. Without `noise` only what was asked for goes on. */
export function step(before: Life, noise = true): Life {
  let l: Life = { ...before, tick: before.tick + 1, now: before.now + 1000 };
  if (l.lost) l = { ...l, now: before.now };
  for (const d of l.due.filter((d) => d.at <= l.tick)) l = d.run({ ...l, due: l.due.filter((x) => x !== d) });
  if (!noise || l.situation || l.lost || l.sources.helper !== "ready") return l;
  if (l.tick % 45 === 20) l = crash(l);
  if (l.tick % 2 === 0) l = idle(l);
  if (l.tick % 6 === 3) l = ask(l);
  return l.tick % 2 ? l : { ...l, app: traffic(l.base, l.tick) };
}

const say = (l: Life, lines: readonly LogLine[]): Life => (lines.length ? { ...l, logs: [...l.logs, ...lines].sort((a, b) => a.time - b.time).slice(-KEEP.logs) } : l);

/** A line that nobody asked for. */
function idle(l: Life): Life {
  const by = new Map(l.base.nodes.map((n) => [n.id, n])), i = l.tick / 2;
  if (l.shop) {
    const next = liveLine(i, l.now), n = by.get(next.node);
    return n && speaks(n) && !(isUp(stateOf(n)) && next.level === "warn") ? say(l, [next]) : l;
  }
  const who = l.base.nodes.filter(speaks);
  return who.length ? say(l, [said(who[(i * 7) % who.length]!, i + 300, l.now)]) : l;
}

/** A request comes in, if there is telemetry to see it by. */
function ask(l: Life): Life {
  if (l.sources.telemetry !== "receiving") return l;
  const i = l.requests + (l.shop ? 0 : 100), made = l.shop ? liveTrace(i, l.now) : { trace: requested(l.base, i, l.now), logs: [] };
  if (!made.trace) return l;
  const up = new Map(l.base.nodes.map((n) => [n.id, n.kind === "external" || isUp(stateOf(n)) || stateOf(n) === "unhealthy" || (stateOf(n) === "starting" && !!n.replicas?.ready)]));
  const cut = cutShort(made.trace, (id) => up.get(id) ?? false, (id) => l.home.get(id)?.name ?? id);
  l = { ...l, requests: l.requests + 1 };
  if (!cut) return l;
  const early = cut.trace.time - cut.trace.duration, moved = { ...cut.trace, time: early };
  const logs = [...made.logs.filter((x) => up.get(x.node) && (!cut.why || x.level === "info" || x.node !== cut.why.node)), ...(cut.why ? [{ time: cut.trace.time + cut.why.at, node: cut.why.node, level: "error" as const, text: cut.why.text, traceId: cut.trace.id }] : [])];
  l = say({ ...l, traces: [moved, ...l.traces].slice(0, KEEP.traces) }, logs.map((x) => ({ ...x, time: Math.min(l.now, x.time - cut.trace.duration) })));
  return l.hidden ? discover(l, moved) : l;
}

/** The lines and senders that a trace proves. */
function discover(l: Life, t: Trace): Life {
  const senders = new Set(t.spans.map((s) => s.node)), by = new Map(t.spans.map((s) => [s.id, s])), pairs = new Set<string>();
  for (const s of t.spans) {
    const from = s.parent && by.get(s.parent)?.node;
    if (from) pairs.add(`${from}>${s.node}`);
    if (s.peer) pairs.add(`${s.node}>${s.peer}`);
  }
  // A worker takes from the queue what another one sent there.
  const known = new Map(l.hidden!.edges.map((e) => [e.id, e])), traced = (e: AppEdge) => (pairs.has(e.id) && known.get(e.id)?.source === "traces" ? known.get(e.id)! : e);
  return withBase(l, { ...l.base, nodes: l.base.nodes.map((n) => (senders.has(n.id) && !n.telemetry ? { ...n, telemetry: true } : n)), edges: l.base.edges.map(traced) });
}

/** What becomes of a request when a part of the way is down: nothing at all, or a failure where it stops. */
export function cutShort(t: Trace, up: (id: string) => boolean, name: (id: string) => string): { trace: Trace; why?: { node: string; at: number; text: string } } | undefined {
  if (!t.spans[0] || !up(t.spans[0].node)) return undefined;
  const by = new Map(t.spans.map((s) => [s.id, s])), gone = new Set<string>();
  for (const s of t.spans) if (!up(s.node) || (s.parent && gone.has(s.parent)) || (s.kind !== "producer" && s.parent && refused(by.get(s.parent)!, up))) gone.add(s.id);
  const failed = new Map<string, string>();
  for (const s of t.spans) {
    if (!gone.has(s.id) && refused(s, up)) failed.set(s.id, `connect ECONNREFUSED ${name(s.peer!)}`);
    const parent = s.parent && !gone.has(s.parent) ? by.get(s.parent) : undefined;
    // A message for a worker that is down waits in the queue: nothing fails.
    if (parent && !up(s.node) && s.kind !== "consumer") failed.set(parent.id, `connect ECONNREFUSED ${name(s.node)}`);
  }
  if (!failed.size) return { trace: gone.size ? { ...t, spans: t.spans.filter((s) => !gone.has(s.id)) } : t };
  const [id, text] = [...failed][0]!;
  for (const from of failed.keys()) for (let s = by.get(from); s?.parent; s = by.get(s.parent)) if (!failed.has(s.parent)) failed.set(s.parent, by.get(s.parent)!.node === s.node ? text : `${name(s.node)} failed`);
  const spans = t.spans.filter((s) => !gone.has(s.id)).map((s) => (failed.has(s.id) ? { ...s, error: failed.get(s.id), ...(s.attributes["http.response.status_code"] && { attributes: { ...s.attributes, "http.response.status_code": "502" } }) } : s));
  const trace: Trace = { ...t, error: true, spans }, first = origin(spanTree(spans)) ?? by.get(id)!;
  return { trace, why: { node: first.node, at: first.start, text: `${spans.find((s) => s.node === first.node)!.name} failed: ${text}` } };
}
const refused = (s: Trace["spans"][number], up: (id: string) => boolean) => !!s.peer && s.kind === "client" && !up(s.peer);

// ---- traffic --------------------------------------------------------------------------

const seed = (id: string) => [...id].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 997, 7);
const wave = (id: string, tick: number) => 1 + 0.11 * Math.sin(tick / 9 + seed(id)) + 0.05 * Math.sin(tick / 2.7 + seed(id) * 3);
const digits = (n: number) => (n < 10 ? Math.round(n * 10) / 10 : Math.round(n));

/** The numbers a moment later. A thing that is down calls nothing, calls to it
 * fail, and what lies behind it is asked less. */
export function traffic(base: App, tick: number): App {
  const calls = base.edges.filter((e) => e.source === "traces" && !e.plumbing), up = new Map(base.nodes.map((n) => [n.id, n.kind === "external" || isUp(stateOf(n)) || stateOf(n) === "unhealthy" || (stateOf(n) === "starting" && !!n.replicas?.ready)]));
  const asked = new Map<string, number>(base.nodes.map((n) => [n.id, 1]));
  for (let round = 0; round < 8; round++) {
    for (const n of base.nodes) {
      const into = calls.filter((e) => e.to === n.id), all = into.reduce((s, e) => s + (e.rps ?? 0), 0);
      asked.set(n.id, up.get(n.id) ? (all ? into.reduce((s, e) => s + (e.rps ?? 0) * asked.get(e.from)!, 0) / all : 1) : 0);
    }
  }
  return {
    ...base,
    nodes: base.nodes.map((n) => (n.cpu && up.get(n.id) ? { ...n, cpu: digits(n.cpu * wave(n.id, tick) * (0.15 + 0.85 * asked.get(n.id)!)) } : n)),
    edges: base.edges.map((e) => {
      if (e.source !== "traces" || !e.rps) return e;
      const rps = digits(e.rps * asked.get(e.from)! * wave(e.id, tick));
      // Of no calls there is nothing more to say.
      if (!rps) return { id: e.id, from: e.from, to: e.to, source: e.source, rps };
      return up.get(e.to) ? { ...e, rps } : { ...e, rps, errors: 1, p50: 1, p95: 2 };
    }),
  };
}

const withBase = (l: Life, base: App): Life => ({ ...l, base, app: traffic(base, l.tick) });
const patch = (l: Life, id: string, change: Partial<AppNode>): Life => withBase(l, { ...l.base, nodes: l.base.nodes.map((n) => (n.id === id ? { ...n, ...change } : n)) });
const later = (l: Life, ticks: number, run: Step): Life => ({ ...l, due: [...l.due, { at: l.tick + ticks, run }] });
const find = (l: Life, id: string) => l.base.nodes.find((n) => n.id === id);
const busy = (l: Life, id: string, word?: string): Life => { const { [id]: _, ...rest } = l.busy ?? {}; return { ...l, busy: word ? { ...rest, [id]: word } : rest }; };
const pods = (n: AppNode, ready: number) => (n.replicas ? { replicas: { ...n.replicas, ready } } : {});

/** One in a crash loop tries again, and fails again. */
function crash(l: Life): Life {
  for (const n of l.base.nodes) if (stateOf(n) === "failing" && !l.busy?.[n.id]) l = comeUp(l, n.id);
  return l;
}

/** Starts, and ends as it was in the beginning: some are not healthy for long. */
function comeUp(l: Life, id: string): Life {
  const n = find(l, id), first = l.home.get(id);
  if (!n || !first) return l;
  l = say(patch(l, id, { status: "starting", since: l.now, reason: "the container was created, its program starts", cpu: undefined, memory: undefined, ...pods(n, 0) }), [{ time: l.now, node: id, level: "info", text: `starting ${n.name}` }]);
  return later(l, first.status === "failing" ? 5 : 3, (x) => {
    const at = { since: x.now, reason: undefined, cpu: first.cpu, memory: first.memory };
    if (stateOf(find(x, id)!) !== "starting") return x;
    if (first.status === "failing") return say(busy(patch(x, id, { status: "failing", since: x.now, reason: first.reason, restarts: (n.restarts ?? 0) + 1 }), id), [{ time: x.now, node: id, level: "error", text: x.shop ? "java.lang.OutOfMemoryError: Java heap space\n\tat com.shop.indexer.CatalogReader.readAll(CatalogReader.java:63)\n\tat com.shop.indexer.Main.main(Main.java:29)" : "fatal: could not read the configuration: DATABASE_URL is not set" }]);
    if (n.kind === "job") return later(say(busy(patch(x, id, { ...at, status: "running" }), id), [{ time: x.now, node: id, level: "info", text: "nothing to migrate" }]), 4, (y) => patch(y, id, { status: "completed", since: y.now, reason: "finished with exit code 0 after 4 s" }));
    if (first.status === "starting") return busy(patch(x, id, { ...first, since: x.now }), id);
    const up = say(busy(patch(x, id, { ...at, status: "running", ...pods(n, n.replicas?.want ?? 0) }), id), [{ time: x.now, node: id, level: "info", text: n.ports?.length ? `listening on :${n.ports[0]}` : "ready" }]);
    // What it is now connected to can be seen.
    const seen = later(up, 3, (y) => (n.status === "stopped" || n.status === "absent" ? withBase(y, { ...y.base, edges: y.base.edges.map((e) => (e.from === id && e.source === "declared" ? { ...e, source: "sockets" as const } : e)) }) : y));
    return first.status === "unhealthy" ? later(seen, 14, (y) => (stateOf(find(y, id)!) === "running" ? patch(y, id, { status: "unhealthy", reason: first.reason, since: y.now }) : y)) : seen;
  });
}

// ---- what the user can do -------------------------------------------------------------------

const quits = (l: Life, id: string): Life => say(l, [{ time: l.now, node: id, level: "info", text: "received SIGTERM, shutting down" }]);
export const restart = (id: string): Step => (l) => (l.busy?.[id] ? l : comeUp(quits(busy(l, id, "Restarting"), id), id));
export const start = (id: string): Step => (l) => (l.busy?.[id] ? l : comeUp(busy(l, id, "Starting"), id));
export const stop = (id: string): Step => (l) => (l.busy?.[id] ? l : later(quits(busy(l, id, "Stopping"), id), 2, (x) => {
  const n = find(x, id);
  return n ? patch(busy(x, id), id, { status: "stopped", since: x.now, reason: "exited with code 0", cpu: undefined, memory: undefined, ...pods(n, 0) }) : x;
}));
export const setKind = (id: string, kind?: Kind, product?: string): Step => (l) => {
  const corrected = new Set(l.corrected), first = l.home.get(id);
  if (kind) corrected.add(id);
  else corrected.delete(id);
  return patch({ ...l, corrected }, id, kind ? { kind, product, ...(product && { runtime: undefined }) } : { kind: first?.kind, product: first?.product, runtime: first?.runtime });
};

/** The apps are sending already; their numbers appear one trace after another. Fleet stands in where nothing listens. */
export const collect: Step = (l) => later({ ...l, waiting: true, sources: { ...l.sources, telemetry: "none-seen", standIn: l.to } }, 7, (x) => {
  if (x.sources.telemetry === "off") return x;
  const next = ask({ ...x, waiting: false, sources: { ...x.sources, telemetry: "receiving" } });
  return [3, 5, 7, 9].reduce((y, t) => later(y, t, ask), next);
});

/** The user turns it off: what is left of a line is that it was open, and no number is made up for it. */
export const stopCollecting: Step = (l) => withBase({ ...l, waiting: false, hidden: l.hidden ?? l.base, sources: { ...l.sources, telemetry: "off", standIn: undefined } }, {
  ...l.base,
  nodes: l.base.nodes.map((n) => ({ ...n, telemetry: undefined })),
  edges: l.base.edges.map((e): AppEdge => (e.source === "traces" ? { id: e.id, from: e.from, to: e.to, source: "sockets", plumbing: e.plumbing } : e)),
});

/** Everything in `app` starts, a few at a time; or only one group of it, beside what is there. */
export const arrive = (app: App, group?: string): Step => (l) => {
  const there = new Map(l.base.nodes.map((n) => [n.id, n])), late = (n: AppNode) => !["external", "process"].includes(n.kind) && !["stopped", "absent"].includes(n.status) && (!group || n.group === group);
  const nodes = app.nodes.map((n): AppNode => (late(n) ? { ...n, status: "absent", reason: undefined, cpu: undefined, memory: undefined, since: undefined, ...pods(n, 0) } : there.get(n.id) ?? n));
  const now = withBase({ ...l, situation: undefined, home: new Map([...l.home, ...app.nodes.map((n) => [n.id, n] as const)]) }, { ...app, nodes });
  return app.nodes.filter(late).reduce((x, n, i) => later(x, 1 + Math.floor(i / 3), (y) => comeUp(y, n.id)), now);
};
/** The same after some steps that take a while. */
export const goThrough = (steps: readonly Situation[], then: Step, each = 3): Step => (l) => {
  const [next, ...rest] = steps;
  return next ? later({ ...l, situation: next }, each, goThrough(rest, then, each)) : then(l);
};
/** Looks again, and finds the same. */
export const lookAgain: Step = (l) => later({ ...l, trying: true }, 2, (x) => ({ ...x, trying: false }));
export const reconnect: Step = (l) => later({ ...l, trying: true }, 2, (x) => ({ ...x, trying: false, lost: undefined }));
export const startCluster: Step = (l) => later({ ...l, trying: true }, 4, (x) => arrive(APP, "search")({ ...x, trying: false, sources: { ...x.sources, clusters: x.sources.clusters?.map((c) => ({ ...c, state: "on" })) } }));
/** A port of a pod answers in the instance from now on. */
export const publish = (id: string, port: number): Step => (l) => patch(l, id, { published: [...(find(l, id)?.published ?? []), port] });

// ---- what can happen while one looks ---------------------------------------------------------

/** The container that goes when one is removed: one that others call. */
export const leaving = (l: Life): AppNode | undefined => l.base.nodes.find((n) => n.name === "orders" && n.kind !== "external") ?? l.base.nodes.filter((n) => n.kind !== "external" && n.kind !== "process").at(-1);
export const remove = (id: string): Step => (l) => withBase(l, { ...l.base, nodes: l.base.nodes.filter((n) => n.id !== id), edges: l.base.edges.filter((e) => e.from !== id && e.to !== id) });
export const loseHelper: Step = (l) => ({ ...l, sources: { ...l.sources, helper: "failed" } });
export const lose: Step = (l) => ({ ...l, lost: l.now });
export const helperBack: Step = (l) => later({ ...l, trying: true, sources: { ...l.sources, helper: "starting" } }, 3, (x) => ({ ...x, trying: false, sources: { ...x.sources, helper: "ready" } }));
