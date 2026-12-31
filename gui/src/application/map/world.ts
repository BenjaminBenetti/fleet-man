// Where things stand on the ground, from the places they were given, and how
// much of the screen all of it takes.
import { HOME } from "./camera";
import type { P } from "./geometry";
import { tally, type State } from "../shared/words";
import { colFor, EDGE, GAP, ROW, STRIP } from "./grid";
import { OUTSIDE, type Item, type Scene } from "./prepare";

/** A column and a row of the group `g`. */
export interface Spot { g: string; c: number; r: number }
/** Where a group's platform stands, and the columns and rows it keeps. */
export interface Plot { x: number; y: number; cols: number; rows: number }
/** What is remembered of a map between looks at it. */
export interface Places { spots: Record<string, Spot>; plots: Record<string, Plot>; /** How wide a column is. */ col?: number; /** Below each other while every group is collapsed. */ strip?: boolean }

export interface Placed { item: Item; x: number; y: number }
/** A platform, with what is written on it. A collapsed group is named by its block. */
export interface Plate { id: string; x: number; y: number; w: number; h: number; title?: { name: string; counts: { state: State; many: number }[] } }
/** `x`, `y`, `w` and `h` bound all of it. */
export interface World { col: number; /** Names stand beside their blocks. */ beside?: boolean; nodes: Placed[]; plates: Plate[]; at: Map<string, Placed>; x: number; y: number; w: number; h: number }

export const width = (cols: number, col: number) => 2 * EDGE.side + (Math.max(1, cols) - 1) * col;
export const height = (rows: number) => EDGE.back + EDGE.front + (Math.max(1, rows) - 1) * ROW;

export interface Size { id: string; w: number; h: number }
/** Whether two platforms leave no street between them. */
export const meets = (a: Size, p: P, b: Size, q: P) => p.x < q.x + b.w + GAP.x - 0.01 && q.x < p.x + a.w + GAP.x - 0.01 && p.y < q.y + b.h + GAP.y - 0.01 && q.y < p.y + a.h + GAP.y - 0.01;

/** The groups that are collapsed. */
export const folded = (scene: Scene): Set<string> => new Set(scene.items.filter((i) => i.members).map((i) => i.group));
export const sizesOf = (ids: readonly string[], plots: Record<string, Pick<Plot, "cols" | "rows">>, closed: ReadonlySet<string>, col: number): Size[] =>
  ids.map((id) => ({ id, w: width(closed.has(id) ? 1 : plots[id]!.cols, col), h: height(closed.has(id) ? 1 : plots[id]!.rows) }));
/** The groups with something in them, and what is outside as one more. */
export const groupsOf = (scene: Scene): string[] => (scene.items.some((i) => i.group === OUTSIDE) ? [...scene.groups.map((g) => g.id), OUTSIDE] : scene.groups.map((g) => g.id));

export function layout(scene: Scene, places: Places): World {
  const closed = folded(scene), ids = groupsOf(scene).filter((g) => places.plots[g]), nodes: Placed[] = [], col = places.col ?? colFor(scene.items.length);
  if (places.strip && closed.size && closed.size === scene.groups.length) return strip(scene, col);
  const names = new Map(scene.groups.map((g) => [g.id, g.name]));
  const titleOf = (g: string) => (closed.has(g) || g === OUTSIDE ? undefined : { name: names.get(g) ?? g, counts: tally(scene.items.flatMap((i) => (i.group === g && i.node ? [i.node] : []))).map((c) => ({ state: c.state, many: c.nodes.length })) });
  const plates: Plate[] = sizesOf(ids, places.plots, closed, col).map((s) => ({ ...s, x: places.plots[s.id]!.x, y: places.plots[s.id]!.y, title: titleOf(s.id) })), at = new Map(plates.map((p) => [p.id, p]));
  for (const item of scene.items) {
    const s = item.members ? { c: 0, r: 0 } : places.spots[item.id], p = at.get(item.group);
    if (s && p) nodes.push({ item, x: p.x + EDGE.side + s.c * col, y: p.y + EDGE.back + s.r * ROW });
  }
  const x = Math.min(0, ...plates.map((p) => p.x)), y = Math.min(0, ...plates.map((p) => p.y));
  return {
    col, nodes, plates: plates.filter((p) => p.id !== OUTSIDE), at: new Map(nodes.map((n) => [n.item.id, n])),
    x, y, w: Math.max(0, ...plates.map((p) => p.x + p.w)) - x, h: Math.max(0, ...plates.map((p) => p.y + p.h)) - y,
  };
}

/** Below each other, each a little to the left of the one before, so that it is a
 * straight column on the screen: a sidebar has no width to give away. */
function strip(scene: Scene, col: number): World {
  const left = Math.tan((HOME.yaw * Math.PI) / 180), all = scene.items.map((item, i) => ({ item, x: Math.round((i * (STRIP.h + STRIP.gap) * left) / 0.25) * 0.25, y: i * (STRIP.h + STRIP.gap) }));
  const nodes = all.map(({ item, x, y }): Placed => ({ item, x: x + STRIP.x, y: y + STRIP.y })), x = Math.min(0, ...all.map((n) => n.x));
  return {
    col, beside: true, nodes, at: new Map(nodes.map((n) => [n.item.id, n])), x, y: 0, w: STRIP.w - x, h: nodes.length * (STRIP.h + STRIP.gap) - STRIP.gap,
    plates: all.flatMap((n) => (n.item.members ? [{ id: n.item.group, x: n.x, y: n.y, w: STRIP.w, h: STRIP.h }] : [])),
  };
}
