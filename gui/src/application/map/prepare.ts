// Turns what the daemon says into what the map draws: nothing is dropped, and
// nothing here throws on data it does not expect.
import type { App, AppEdge, AppGroup, AppNode, EdgeSource, Kind } from "../model";
import { demand } from "../shared/demand";
import { isForm, type Form, type Slices } from "./shapes";
import { isPast, isUp, stateOf, troubles, worst, type Sign, type State, type Trouble } from "../shared/words";

export const LOOSE = "@loose", OUTSIDE = "@outside";
// Reserve our synthetic groups without restricting names in the input.
const groupKey = (id: string) => id.startsWith("@") ? `@${id}` : id;
export const linkKey = (from: string, to: string) =>
  from.includes("\n") || to.includes("\n") ? JSON.stringify([from, to]) : `${from}\n${to}`;

export interface Item {
  id: string;
  name: string;
  form: Form;
  state: Sign;
  /** Why it wants a look, if it does. */
  trouble?: Trouble;
  group: string;
  slices?: Slices;
  /** The node it stands for; a collapsed group has none. */
  node?: AppNode;
  /** The nodes of a collapsed group, and the states to draw them in, the worst first. */
  members?: AppNode[];
  cubes?: State[];
  groupKind?: AppGroup["kind"];
}
export interface Line {
  id: string;
  from: string;
  to: string;
  source: EdgeSource;
  rps?: number;
  errors?: number;
  p50?: number;
  p95?: number;
  plumbing: boolean;
  /** One of its ends does not run: it was open once. */
  past?: boolean;
  /** The edges it stands for: more than one next to a collapsed group. */
  edges: AppEdge[];
}
export interface Scene { groups: AppGroup[]; items: Item[]; lines: Line[]; /** The item that stands for a node. */ itemOf: Map<string, string> }

const PROVEN: Record<EdgeSource, number> = { traces: 2, sockets: 1, declared: 0 };
const kindOf = (n: AppNode): Kind => (isForm(n.kind) && (n.kind as string) !== "group" ? n.kind : "unknown");

/** A cube for each container of a collapsed group, or for as many as there is
 * room for: those in trouble always have one. */
const CUBES = 9, SHOWN: State[] = ["failing", "unhealthy", "unknown", "starting", "stopped", "absent", "running", "completed"];
function cubesOf(states: readonly State[]): State[] {
  const sorted = [...states].sort((a, b) => SHOWN.indexOf(a) - SHOWN.indexOf(b));
  if (sorted.length <= CUBES) return sorted;
  // At least one that runs, should any.
  const running = sorted.includes("running");
  return [...sorted.slice(0, CUBES - +running), ...(running ? (["running"] as const) : [])];
}

/** Hide collector traffic before folding groups: otherwise a socket to the
 * collector can change the meaning of a dependency to its neighbour. An
 * explicit selection, e.g. in the details, still reveals its own connection. */
export function forMap(app: App, plumbing: boolean, chosen?: string, route?: readonly string[]): App {
  if (plumbing || !app.edges.some((e) => e.plumbing)) return app;
  const path = new Set(route);
  return { ...app, edges: app.edges.filter((e) => !e.plumbing || chosen === e.id || path.has(e.id)) };
}

export function prepare(app: App, collapsed: ReadonlySet<string> = new Set()): Scene {
  const groups = new Map<string, AppGroup>(), items = new Map<string, Item>(), itemOf = new Map<string, string>(), bad = troubles(app), byId = new Map(app.nodes.map((n) => [n.id, n]));
  for (const g of app.groups) {
    const id = groupKey(g.id);
    if (!groups.has(id)) groups.set(id, { ...g, id });
  }
  const cubes = new Map<string, string>();
  for (const g of collapsed) {
    let id = `group:${g}`;
    while (byId.has(id)) id = `!${id}`;
    cubes.set(g, id);
  }
  const used = new Set<string>();
  for (const n of app.nodes) {
    if (itemOf.has(n.id)) continue;
    const kind = kindOf(n), outside = kind === "external";
    let group = outside ? OUTSIDE : n.group === undefined ? LOOSE : groupKey(n.group);
    if (!outside && !groups.has(group)) {
      group = LOOSE;
      groups.set(LOOSE, { id: LOOSE, name: "Not in a project", kind: "containers" });
    }
    used.add(group);
    const whole = cubes.get(group);
    if (whole && !outside) {
      const at = items.get(whole);
      if (at) at.members!.push(n);
      else items.set(whole, { id: whole, name: groups.get(group)!.name, form: "group", state: "running", group, members: [n], groupKind: groups.get(group)!.kind });
      itemOf.set(n.id, whole);
    } else {
      items.set(n.id, { id: n.id, name: n.name?.trim() || "unnamed", form: kind, state: stateOf(n), trouble: bad.get(n.id), group, slices: n.replicas, node: n });
      itemOf.set(n.id, n.id);
    }
  }
  for (const i of items.values()) if (i.members) {
    const states = i.members.map(stateOf);
    i.state = worst(states);
    i.trouble = [...bad].find(([id]) => i.members!.some((n) => n.id === id))?.[1];
    i.cubes = cubesOf(states);
    i.slices = { ready: i.members.filter((n) => isUp(stateOf(n))).length, want: i.members.length };
  }

  const lines = new Map<string, Line>();
  for (const e of app.edges) {
    const from = itemOf.get(e.from), to = itemOf.get(e.to);
    // Itself, or an end that is not on the map (it may come with the next snapshot).
    if (!from || !to || from === to) continue;
    const id = linkKey(from, to), at = lines.get(id);
    if (at) at.edges.push(e);
    else lines.set(id, { id, from, to, source: e.source, plumbing: !!e.plumbing, edges: [e] });
  }
  // A collapsed group can have several connections with the same neighbour.
  // Do the arithmetic once. In particular, a socket adds no measured calls,
  // and a missing failure rate is not a measurement of zero failures.
  for (const line of lines.values()) {
    const { edges } = line;
    if (edges.length > 1) {
      edges.sort((a, b) => PROVEN[b.source] - PROVEN[a.source]);
      line.source = edges[0]!.source;
      line.plumbing = edges.every((e) => e.plumbing);
    }
    line.past = line.source === "sockets" && edges.every((e) => e.source !== "sockets" || isPast(e, byId));
    if (line.source !== "traces") continue;
    if (edges[1]?.source === "traces") {
      // Different connections' percentiles cannot be combined.
      Object.assign(line, demand(edges));
    } else {
      const { rps, errors, p50, p95 } = edges[0]!;
      Object.assign(line, { rps, errors, p50, p95 });
    }
  }
  return { groups: [...groups.values()].filter((g) => used.has(g.id)), items: [...items.values()], lines: [...lines.values()], itemOf };
}
