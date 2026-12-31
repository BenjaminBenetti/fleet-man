// Gives everything on the map its place and keeps it: x runs with the calls,
// from what is called first to the stores; y runs down the rows, towards the
// reader. Pure functions: the same application gives the same map, and a place
// once given is kept until Tidy.
import { arrange, isEntry, isStore, mean } from "./arrange";
import { fitWorld, TOOLS } from "./boxes";
import { HOME, viewOf } from "./camera";
import { COL, colFor } from "./grid";
import { inOrder, linksOf, makeRoom, pack } from "./pack";
import { OUTSIDE, type Item, type Scene } from "./prepare";
import { lengthOf, Router } from "./routing";
import { folded, groupsOf, height, layout, sizesOf, width, type Places, type Plot, type Spot } from "./world";

/** How many arrangements are drawn in full before one is chosen, and the shapes
 * a platform is tried in, as times as wide as high. */
const TRIED = 3, SHAPES = [0.5, 0.75, 1, 1.4, 2, 3];
/** Above this many lines an arrangement is judged by where its blocks stand. */
const MANY = 120;
/** About how high the map is in the panel. */
const HIGH = 654;
// Leave room for removed projects to come back, without packing every
// temporary project the instance has ever run into the next arrangement.
const SPARE_GROUPS = 16;

interface Shape { spots: Record<string, Spot>; cols: number; rows: number }
interface Try { places: Places; cost: number }
/** A fresh arrangement: the first look at a map, and Tidy. A few that look good
 * on paper get their lines, and the one that is largest then is kept. */
export function tidy(scene: Scene, wide = 1.3, before: Places | undefined = undefined): Places {
  const closed = folded(scene), links = linksOf(scene), ids = [...inOrder(scene), ...groupsOf(scene).filter((g) => g === OUTSIDE)], alone = ids.length === 1, tries = new Map<string, Try>(), col = colFor(scene.items.length);
  if (!ids.length) return { spots: {}, plots: {} };
  const shapes = new Map(ids.map((id): [string, Shape[]] => {
    const items = scene.items.filter((i) => i.group === id), kept = closed.has(id) ? before?.plots[id] : undefined;
    const all = (closed.has(id) ? [1] : alone ? [wide] : SHAPES).map((s) => ({ ...arrange(items, scene.lines, s, alone, col), ...(kept && { cols: kept.cols, rows: kept.rows }) }));
    return [id, [...new Map(all.map((x) => [JSON.stringify(x), x])).values()]];
  }));
  // Every platform in the shape that makes the whole largest, one after the
  // other, until none can be bettered; from a wide start and from a tall one.
  // Beyond twenty projects the initial packing is enough. Trying pairs in
  // every order would keep terminals in this renderer waiting for seconds.
  let left = ids.length > 20 ? 0 : 30 + 25_000 / ids.length ** 3;
  const judge = (pick: ReadonlyMap<string, number>, order?: readonly string[]): number => {
    const of = (id: string) => shapes.get(id)![pick.get(id)!]!, grids = Object.fromEntries(ids.map((id) => [id, { cols: of(id).cols, rows: of(id).rows }])), packed = pack(sizesOf(order ?? ids, grids, closed, col), links, wide, {}, !!order);
    for (const { at, cost } of packed) {
      const plots = Object.fromEntries(ids.map((id) => [id, { ...grids[id]!, ...at[id]! }])), key = JSON.stringify([plots, [...pick]]);
      if (!tries.has(key)) tries.set(key, { cost, places: { spots: Object.assign(Object.create(null), ...ids.map((id) => of(id).spots)), plots, col } });
    }
    left--;
    return packed[0]!.cost;
  };
  const open = ids.filter((id) => shapes.get(id)!.length > 1);
  for (const start of open.length ? [0, 0.5, 1] : [0]) {
    const pick = new Map(ids.map((id) => [id, Math.round(start * (shapes.get(id)!.length - 1))]));
    let least = judge(pick);
    for (let better = true, round = 0; better && round < 4; round++) {
      better = false;
      for (const id of open) for (let k = 0; k < shapes.get(id)!.length && left > 0; k++) {
        const was = pick.get(id)!;
        if (k === was) continue;
        pick.set(id, k);
        const cost = judge(pick);
        if (cost < least - 1e-6) [least, better] = [cost, true];
        else pick.set(id, was);
      }
    }
    // Then in another order, each two swapped once.
    for (let i = 0; i < ids.length; i++) for (let j = i + 1; j < ids.length && left > 0; j++) { const order = [...ids]; [order[i], order[j]] = [order[j]!, order[i]!]; judge(pick, order); }
  }
  const best = [...tries.values()].sort((a, b) => a.cost - b.cost).slice(0, scene.lines.length > MANY || ids.length > 20 ? 1 : TRIED);
  const places = best.length === 1 ? best[0]!.places : best.map(({ places: p }) => ({ p, cost: drawn(scene, p, wide) })).reduce((a, b) => (b.cost < a.cost - 1e-6 ? b : a)).p;
  // The places inside a collapsed group wait for it to be opened again.
  if (wide < 0.8 && closed.size > 1 && closed.size === scene.groups.length) places.strip = true;
  if (before && closed.size) for (const [id, s] of Object.entries(before.spots)) if (closed.has(s.g)) places.spots[id] ??= s;
  return places;
}
/** How small the map has to be drawn with its lines, how far those run, and
 * what of it they run across. */
function drawn(scene: Scene, places: Places, wide: number): number {
  const world = layout(scene, places), routes = new Router().route(world, scene.lines.filter((l) => !l.plumbing));
  // A way round costs more than the same length straight on.
  const long = routes.reduce((s, r) => { const a = world.at.get(r.from)!, b = world.at.get(r.to)!, n = lengthOf(r.points); return s + n + 2 * Math.max(0, n - 1.4 * (Math.abs(a.x - b.x) + Math.abs(a.y - b.y)) - 2); }, 0) / world.nodes.length;
  return (1 + 0.03 * long + 0.004 * routes.reduce((s, r) => s + r.bad, 0)) / (fitWorld(world, viewOf(HOME), HIGH * wide, HIGH, routes, 9, TOOLS)?.zoom ?? 0.01);
}

/** Gives a place to everything that has none, and moves nothing that has one,
 * except to make room for a group that grew. */
export function settle(scene: Scene, before: Places | undefined, wide = 1.3): Places {
  if (!scene.items.length) return before ?? { spots: {}, plots: {} };
  if (!before || !scene.items.some((i) => Object.hasOwn(before.plots, i.group))) return tidy(scene, wide, before);
  const col = before.col ?? colFor(scene.items.length);
  // Preferences come back through JSON with ordinary object prototypes.
  const spots: Places["spots"] = Object.assign(Object.create(null), before.spots);
  const plots: Places["plots"] = Object.create(null);
  for (const [id, plot] of Object.entries(before.plots)) plots[id] = { ...plot };
  const closed = folded(scene), here = new Set(scene.items.map((i) => i.id)), sizes = () => sizesOf(Object.keys(plots), plots, closed, col);
  const groups = new Set(groupsOf(scene));
  const forgotten = Object.keys(plots).filter((id) => !groups.has(id)).slice(0, -SPARE_GROUPS);
  let changed = forgotten.length > 0;
  for (const id of forgotten) delete plots[id];
  if (changed) for (const [id, s] of Object.entries(spots)) if (!plots[s.g]) delete spots[id];
  for (const id of groups) {
    const items = scene.items.filter((i) => i.group === id), known = plots[id], one = closed.has(id);
    const fresh = items.filter((i) => spots[i.id]?.g !== id), mixed = clash(items, spots);
    if (known && (one || (!fresh.length && !mixed))) continue;
    changed = true;
    if (!known) {
      const a = arrange(items, scene.lines, 1.5, false, col);
      Object.assign(spots, a.spots);
      const standing = Object.fromEntries(Object.entries(plots).map(([k, p]) => [k, { x: p.x, y: p.y }]));
      plots[id] = { x: 0, y: 0, cols: a.cols, rows: a.rows };
      Object.assign(plots[id], pack(sizes(), linksOf(scene), wide, standing)[0]!.at[id]);
    } else if (fresh.length === items.length) {
      // First opening or a wholly new set of workloads. Old positions can
      // be outside the smaller replacement, invalidating the saved layout.
      for (const [key, s] of Object.entries(spots)) if (s.g === id) delete spots[key];
      const a = arrange(items, scene.lines, 1.2, false, col);
      Object.assign(spots, a.spots);
      Object.assign(known, { cols: a.cols, rows: a.rows });
    } else for (const i of mixed ? items : fresh) give(i, items, scene, spots, known, here);
  }
  // One that grew, or was opened again, pushes its neighbours aside.
  const all = sizes();
  for (const s of all) if (makeRoom(plots, all, s.id)) changed = true;
  return changed ? { ...before, spots, plots, col } : before;
}

function clash(items: readonly Item[], spots: Record<string, Spot>): boolean {
  const at = items.flatMap((i) => (spots[i.id] ? [`${spots[i.id]!.c} ${spots[i.id]!.r}`] : []));
  return new Set(at).size < at.length;
}

/** A new item takes a place in the column it belongs to: one never used, one
 * whose owner is gone, or a new row or column at the end. */
function give(item: Item, items: readonly Item[], scene: Scene, spots: Record<string, Spot>, plot: Plot, here: ReadonlySet<string>): void {
  // Whose each place is, and which are kept for items that are gone.
  const own = new Set(items.map((i) => i.id)), taken = new Set<string>(), kept = new Map<string, string>();
  for (const [id, s] of Object.entries(spots)) {
    if (s.g !== item.group || id === item.id) continue;
    if (here.has(id)) taken.add(`${s.c} ${s.r}`);
    else kept.set(`${s.c} ${s.r}`, id);
  }
  const now = spots[item.id];
  if (now?.g === item.group && !taken.has(`${now.c} ${now.r}`)) return;
  const col = (ids: string[]) => ids.flatMap((x) => (own.has(x) && x !== item.id && spots[x] ? [spots[x].c] : []));
  const callers = col(scene.lines.filter((l) => l.to === item.id && !l.plumbing).map((l) => l.from)), calls = col(scene.lines.filter((l) => l.from === item.id && !l.plumbing).map((l) => l.to));
  const alike = col(items.filter((i) => (isStore(item) ? isStore(i) : isEntry(item) ? isEntry(i) : !isStore(i) && !isEntry(i))).map((i) => i.id));
  const want = isStore(item) ? (alike.length ? Math.max(...alike) : plot.cols - 1) : callers.length ? Math.max(...callers) + 1 : calls.length ? Math.min(...calls) - 1 : alike.length ? Math.round(mean(alike)) : isEntry(item) ? 0 : Math.floor((plot.cols - 1) / 2);
  const c = Math.max(0, Math.min(plot.cols - 1, want));
  let best: { c: number; r: number } | undefined, least = Infinity;
  for (let x = 0; x < plot.cols; x++) for (let y = 0; y < plot.rows; y++) {
    const key = `${x} ${y}`, cost = Math.abs(x - c) * 4 + (kept.has(key) ? 6 : 0) + y * 0.1;
    if (!taken.has(key) && cost < least) [best, least] = [{ c: x, r: y }, cost];
  }
  // Two columns away from where it belongs is worse than a larger platform.
  if (!best || least >= 8) best = plot.rows < 4 || height(plot.rows + 1) < width(plot.cols, COL) ? { c, r: plot.rows++ } : { c: plot.cols++, r: 0 };
  const evicted = kept.get(`${best.c} ${best.r}`);
  if (evicted) delete spots[evicted];
  spots[item.id] = { g: item.group, ...best };
}

/** Whether Tidy would close gaps that things left behind. */
export function hasGaps(scene: Scene, places: Places): boolean {
  const groups = new Set(groupsOf(scene)), closed = folded(scene);
  return Object.keys(places.plots).some((g) => !groups.has(g)) || [...groups].some((g) => {
    if (closed.has(g)) return false;
    const used = new Set(scene.items.filter((i) => i.group === g).map((i) => places.spots[i.id]?.c));
    return used.size < (places.plots[g]?.cols ?? 0);
  });
}
