// Where the platforms stand next to each other.
import { HOME, viewOf } from "./camera";
import { UNIT, type P } from "./geometry";
import { GAP } from "./grid";
import { linkKey, OUTSIDE, type Scene } from "./prepare";
import { meets, type Plot, type Size } from "./world";

export type Spread = Record<string, P>;
/** How often one group calls another. */
export interface Link { from: string; to: string }

const home = viewOf(HOME), STEP = 0.25;
/** How far a step along one side moves things on the screen along the other:
 * what stands under or beside something is shifted by it, to fill the panel. */
const LEAN = Math.tan((HOME.yaw * Math.PI) / 180);
const snap = (v: number) => Math.round(v / STEP) * STEP;
interface Bounds { x0: number; y0: number; x1: number; y1: number }
export const NOWHERE: Bounds = { x0: Infinity, y0: Infinity, x1: -Infinity, y1: -Infinity };
export function onScreen(b: Bounds, s: Size, at: P): Bounds {
  let { x0, y0, x1, y1 } = b;
  for (const x of [at.x, at.x + s.w]) for (const y of [at.y, at.y + s.h]) {
    const p = home.at(x, y);
    x0 = Math.min(x0, p.x); x1 = Math.max(x1, p.x); y0 = Math.min(y0, p.y - 0.35 * UNIT); y1 = Math.max(y1, p.y);
  }
  return { x0, y0, x1, y1 };
}
/** How small the map has to be drawn to fit a panel `wide` times as wide as high. */
export const shrink = (b: Bounds, wide: number) => Math.max((b.x1 - b.x0) / wide, b.y1 - b.y0);
export interface Packed { at: Spread; cost: number }
/** How many ways to go on are kept while the platforms are placed one after the
 * other: the one that looks best at first may leave a hole that nothing fills. */
const WAYS = 4;
interface Part { at: Spread; standing: readonly Size[]; bounds: Bounds; wires: number; cost: number }
/** Puts each platform next to one that stands, where the map stays largest and
 * calls run to the right. Tried in a few orders; the best comes first. */
export function pack(sizes: readonly Size[], links: readonly Link[], wide: number, fixed: Spread = {}, /** Only in the order they are in. */ asIs = false): Packed[] {
  const known = (s: Size) => Object.hasOwn(fixed, s.id);
  const inner = sizes.filter((s) => s.id !== OUTSIDE && !known(s)), out = sizes.find((s) => s.id === OUTSIDE && !known(s)), area = (s: Size) => s.w * s.h;
  const orders = asIs ? [inner] : [inner, [...inner].sort((a, b) => area(b) - area(a)), [...inner].sort((a, b) => b.h - a.h), [...inner].sort((a, b) => b.w - a.w)];
  const standing = sizes.filter(known), start: Part = { at: { ...fixed }, standing, bounds: standing.reduce((b, s) => onScreen(b, s, fixed[s.id]!), NOWHERE), wires: 0, cost: 0 };
  const many = sizes.length > 10 ? 1 : WAYS, found = new Map<string, Packed>();
  for (const order of orders) {
    let parts = [start];
    for (const s of out ? [...order, out] : order) {
      const next = new Map<string, Part>();
      for (const p of parts) for (const n of places(p, s, links, wide, many)) next.set(JSON.stringify(n.at), n);
      parts = [...next.values()].sort((a, b) => a.cost - b.cost).slice(0, many);
    }
    for (const p of parts) found.set(JSON.stringify(p.at), { at: p.at, cost: shrink(p.bounds, wide) + p.wires * WIRE });
  }
  return [...found.values()].sort((a, b) => a.cost - b.cost);
}
/** What it costs that a call runs one step farther between two platforms. */
const WIRE = 0.045 * UNIT;

/** The best places for one more platform. */
function places({ at, standing, bounds, wires }: Part, s: Size, links: readonly Link[], wide: number, many: number): Part[] {
  const tries: P[] = standing.length ? [] : [{ x: 0, y: 0 }], outside = s.id === OUTSIDE, found: Part[] = [];
  for (const p of standing) {
    // What is outside has no platform to keep its names from the next one.
    const q = at[p.id]!, away = outside ? 0.75 : 0, right = q.x + p.w + GAP.x + away, below = q.y + p.h + GAP.y + away, up = q.y - s.h - GAP.y - away;
    for (const y of [q.y, q.y - LEAN * (p.w + GAP.x), q.y + p.h - s.h]) tries.push({ x: right, y: snap(y) });
    for (const x of [q.x, q.x + LEAN * (p.h + GAP.y), q.x + p.w - s.w]) tries.push({ x: snap(x), y: below });
    if (outside) for (const x of [q.x, q.x + p.w - s.w]) tries.push({ x: snap(x), y: snap(up) });
  }
  for (const t of tries) {
    if (standing.some((p) => meets(s, t, p, at[p.id]!))) continue;
    // What is outside stands at an edge, not in a gap between platforms.
    if (outside && !standing.every((p) => t.x > at[p.id]!.x + p.w) && !standing.every((p) => t.y > at[p.id]!.y + p.h) && !standing.every((p) => t.y + s.h < at[p.id]!.y)) continue;
    const b = onScreen(bounds, s, t);
    let wire = 0;
    for (const l of links) {
      const mine = l.from === s.id || l.to === s.id, other = mine && standing.find((p) => p.id === (l.from === s.id ? l.to : l.from));
      if (!other) continue;
      const [a, pa, z, pz] = l.from === s.id ? [s, t, other, at[other.id]!] : [other, at[other.id]!, s, t];
      const along = pz.x - (pa.x + a.w), aside = Math.abs(pz.y + z.h / 2 - pa.y - a.h / 2);
      wire += (outside ? 3 : 1) * ((along < 0 ? -along * 0.6 : along * 0.3) + aside * 0.5);
    }
    const above = outside && standing.every((p) => t.y < at[p.id]!.y) ? UNIT : 0;
    found.push({ at: { ...at, [s.id]: t }, standing: [...standing, s], bounds: b, wires: wires + wire, cost: shrink(b, wide) + (wires + wire) * WIRE + (t.x + t.y) * 0.01 + above });
  }
  // There is always room at the right of everything.
  if (!found.length) { const t = { x: Math.max(...standing.map((p) => at[p.id]!.x + p.w)) + GAP.x, y: 0 }; return [{ at: { ...at, [s.id]: t }, standing: [...standing, s], bounds: onScreen(bounds, s, t), wires, cost: Infinity }]; }
  return found.sort((a, b) => a.cost - b.cost).slice(0, many);
}

/** Moves what a platform that grew now stands on, and nothing else. */
export function makeRoom(plots: Record<string, Plot>, sizes: readonly Size[], grown: string): boolean {
  const at = new Map(sizes.map((s) => [s.id, s])), queue = [grown];
  let moved = false;
  for (let n = 0; queue.length && n < 400; n++) {
    const a = at.get(queue.shift()!)!, p = plots[a.id]!;
    for (const b of sizes) {
      const q = plots[b.id]!;
      if (b.id === a.id || !meets(a, p, b, q)) continue;
      const right = p.x + a.w + GAP.x - q.x, down = p.y + a.h + GAP.y - q.y;
      if (right <= down) q.x += right;
      else q.y += down;
      moved = true;
      queue.push(b.id);
    }
  }
  return moved;
}

/** Groups in reading order: what calls the others first, monitoring last. */
export function inOrder(scene: Scene): string[] {
  const into = new Map<string, Set<string>>();
  for (const l of linksOf(scene)) into.set(l.to, (into.get(l.to) ?? new Set()).add(l.from));
  const watching = (g: string) => scene.items.filter((i) => i.group === g).every((i) => i.form === "observability" || i.form === "collector" || i.form === "admin");
  const left = scene.groups.map((g) => g.id), out: string[] = [], size = (g: string) => scene.items.reduce((n, i) => n + +(i.group === g), 0);
  const kind = new Map(scene.groups.map((g) => [g.id, g.kind]));
  while (left.length) {
    const cost = (g: string) => (watching(g) ? 1000 : 0) + 10 * [...(into.get(g) ?? [])].filter((x) => left.includes(x)).length - (kind.get(g) === "instance" ? 5 : 0) - Math.min(4, size(g) / 10);
    const next = left.reduce((a, b) => (cost(b) < cost(a) - 1e-9 ? b : a));
    out.push(next);
    left.splice(left.indexOf(next), 1);
  }
  return out;
}
export function linksOf(scene: Scene): Link[] {
  const of = new Map(scene.items.map((i) => [i.id, i.group])), seen = new Map<string, Link>();
  for (const l of scene.lines) {
    const from = of.get(l.from)!, to = of.get(l.to)!;
    if (from !== to && !l.plumbing) seen.set(linkKey(from, to), { from, to });
  }
  return [...seen.values()];
}
