import { createContext, useContext } from "react";
import type { App, AppEdge, AppNode, ForwardedPort, Kind, LogLine, Selection, Sources, Trace } from "../model";
import type { Highlight } from "../shared/highlight";
import type { Scope } from "./lib/scope";

export type DetailAction = "logs" | "start" | "stop" | "restart" | "shell" | "openPort" | "forwardPort" | "setKind";

export interface DetailActions {
  /** Check against the actions advertised for this node in the latest snapshot. */
  can?(id: string, action: DetailAction, port?: number): boolean;
  restart?(id: string): void;
  stop?(id: string): void;
  start?(id: string): void;
  shell?(id: string): void;
  openPort?(id: string, port: number): void;
  forwardPort?(id: string, port: number): void;
  closeForward?(id: string, port: number): void;
  /** With no kind, use what the detector found again. */
  setKind?(id: string, kind?: Kind, product?: string): void;
  forget?(group: string): void;
  collectTelemetry?(on: boolean): void;
}

export interface DetailData {
  app: App;
  forwards?: readonly ForwardedPort[];
  logs: readonly LogLine[];
  traces: readonly Trace[];
  sources?: Sources;
  /** Where the apps send their telemetry: "otel-collector:4317". */
  to?: string;
  loadingLogs?: boolean;
  pollingLogs?: boolean;
  logError?: string;
  droppedLogs?: number;
  retryLogs?(): void;
  now: number;
  /** Time and cause of a stale view. */
  halted?: { at: number; why: string };
  actions: DetailActions;
  /** What is being done to a node right now. */
  busy: Readonly<Record<string, string>>;
}

export type Tab = "overview" | "logs" | "traces";
/** Where to return after following a link. Keep a copy of an opened request
 * because the daemon evicts older traces as new ones come in. */
export interface Place {
  selection: Selection;
  tab?: Tab;
  trace?: Trace;
  span?: string;
  picked?: Scope;
  streams?: string;
  opener?: string;
}
export interface Anchor { key: string | number; within: number }
/** Where the reader was in each list, for as long as the details are open. */
export interface Places { rows: Map<string, Anchor>; logs: Map<string, { follow: boolean; seen: number }> }

export interface Detail extends DetailData {
  nodes: ReadonlyMap<string, AppNode>;
  edges: ReadonlyMap<string, AppEdge>;
  /** The colour a node has in lists and bars, always beside its name. */
  hue(id: string): string;
  name(id: string): string;
  go(to: Place): void;
  highlight(path: Highlight | undefined): void;
  places: Places;
}

const Context = createContext<Detail | undefined>(undefined);
export const DetailProvider = Context.Provider;
export function useDetail(): Detail {
  const d = useContext(Context);
  if (!d) throw new Error("useDetail outside <Detail>");
  return d;
}

/** Projects often both call one of their services "api". Qualify only
 * ambiguous names in combined logs, so that copied lines carry the same key. */
export function namesOf(app: App): Map<string, string> {
  const groups = new Map(app.groups.map((g) => [g.id, g.name]));
  const seen = new Set<string>(), repeated = new Set<string>();
  for (const n of app.nodes) {
    if (seen.has(n.name)) repeated.add(n.name);
    seen.add(n.name);
  }
  const names = new Map<string, string>();
  for (const n of app.nodes) {
    const prefix = repeated.has(n.name) && n.group && groups.get(n.group);
    names.set(n.id, prefix ? `${prefix}/${n.name}` : n.name);
  }
  return names;
}

const HUES = 5, STORES = 4;

/** A colour for every node that is seen in traces: strong ones for the user's
 * own code, pale ones for what it stands on. The rest stays grey. There are few
 * colours that can be told apart, so those that are seen together in one trace,
 * being one or two calls from each other, get different ones. `known` are the
 * colours given before: a node keeps its own when others come and go. */
export function huesOf(app: App, known: ReadonlyMap<string, string> = new Map()): Map<string, string> {
  const out = new Map<string, string>(), next = new Map<string, Set<string>>(), called = new Set<string>();
  for (const node of app.nodes) {
    const hue = known.get(node.id);
    if (hue) out.set(node.id, hue);
  }
  const join = (a: string, b: string) => (next.get(a) ?? next.set(a, new Set()).get(a)!).add(b);
  for (const e of app.edges) if (e.source === "traces") { join(e.from, e.to); join(e.to, e.from); called.add(e.to); }
  const around = (id: string) => { const one = [...(next.get(id) ?? [])]; return new Set([...one, ...one.flatMap((x) => [...(next.get(x) ?? [])])].filter((x) => x !== id)); };
  const pick = (id: string, of: string, many: number) => {
    const near = around(id), used = Array.from({ length: many }, () => 0);
    for (const [other, hue] of out) { const k = hue.startsWith(of) && hue !== NEUTRAL ? parseInt(hue.slice(of.length), 10) - 1 : -1; if (k >= 0) used[k]! += near.has(other) ? 1000 : 1; }
    return `${of}${used.indexOf(Math.min(...used)) + 1})`;
  };
  for (const n of [...app.nodes].sort((a, b) => Number(!!b.telemetry) - Number(!!a.telemetry))) {
    const own = !n.product && n.kind !== "external", had = out.get(n.id) ?? NEUTRAL;
    if (own ? had !== NEUTRAL && had.startsWith(STRONG) : had !== NEUTRAL) continue;
    out.delete(n.id);
    out.set(n.id, own ? pick(n.id, STRONG, HUES) : called.has(n.id) || n.telemetry ? pick(n.id, PALE, STORES) : NEUTRAL);
  }
  return out;
}
const NEUTRAL = "var(--av-hue-0)", STRONG = "var(--av-hue-", PALE = "var(--av-store-";
