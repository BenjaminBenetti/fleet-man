// Where the words on the lines go: on a stretch that belongs to that line alone,
// and on nothing else that has to be read. One that finds no such place is left
// out, the least important first. Pure; it knows nothing of what the words say.
import { type } from "./camera";
import { meet, type Box, type P, type View } from "./geometry";
import { sharedCells, type Route } from "./routing";

export interface Wish { id: string; text: string; /** The higher come first. */ weight: number; /** It is what the reader asked for: it always finds a place. */ must?: boolean }
/** Its middle. */
export interface Chip extends P { id: string; text: string; must?: boolean }

export const chipBox = (text: string, zoom: number): { width: number; height: number } => ({ width: text.length * 0.55 * type(zoom).note + 14 / zoom, height: type(zoom).note * 1.45 + 4 / zoom });

// One projected cell per visit. At 200 lines there can be over 17,000
// of them: only inspect those near the proposed position of a label.
const TILE = 48;
const tile = (px: number) => Math.floor(px / TILE);
type Visit = { p: P; id: string };

export function chipGrid(routes: ReadonlyMap<string, Route>, view: View, shared = sharedCells(routes.values())) {
  const rows = new Map<number, Map<number, Visit[]>>();
  for (const r of routes.values()) for (const c of r.cells) {
    const p = view.at(c.x, c.y), x = tile(p.x), y = tile(p.y);
    let row = rows.get(y);
    if (!row) rows.set(y, row = new Map());
    let bucket = row.get(x);
    if (!bucket) row.set(x, bucket = []);
    bucket.push({ p, id: r.id });
  }
  const over = (b: Box, id: string) => {
    let count = 0;
    const right = b.x + b.width, bottom = b.y + b.height;
    for (let y = tile(b.y); y <= tile(bottom); y++) {
      const row = rows.get(y);
      if (!row) continue;
      for (let x = tile(b.x); x <= tile(right); x++) {
        const bucket = row.get(x);
        if (!bucket) continue;
        for (const v of bucket) if (v.id !== id && v.p.x > b.x && v.p.x < right && v.p.y > b.y && v.p.y < bottom) count++;
      }
    }
    return count;
  };
  return { shared, over };
}

export function placeChips(wishes: readonly Wish[], routes: ReadonlyMap<string, Route>, view: View, zoom: number, taken: readonly Box[], grid = chipGrid(routes, view)): Chip[] {
  const out: Chip[] = [], boxes = [...taken];
  for (const w of [...wishes].sort((a, b) => b.weight - a.weight || (a.id < b.id ? -1 : 1))) {
    const r = routes.get(w.id);
    if (!r) continue;
    const { width, height } = chipBox(w.text, zoom), alone = r.cells.map((c) => !grid.shared(c)), n = r.cells.length, tries: { at: P; cost: number }[] = [];
    r.cells.forEach((c, i) => {
      // The ends belong to the blocks and the arrowhead.
      if (i < 1 || i > n - 3) return;
      const own = alone[i] && alone[i - 1] && alone[i + 1];
      if (!own && !w.must) return;
      const p = view.at(c.x, c.y), aside = Math.abs(i / n - 0.5) * 3 + (own ? 0 : 6);
      tries.push({ at: p, cost: aside });
      // Beside the line, still touching it.
      for (const side of [-1, 1]) tries.push({ at: { x: p.x + side * (width / 2 - 5 / zoom), y: p.y }, cost: aside + 1.2 }, { at: { x: p.x, y: p.y + side * (height / 2) }, cost: aside + 1 });
    });
    tries.sort((a, b) => a.cost - b.cost);
    const box = (p: P): Box => ({ x: p.x - width / 2, y: p.y - height / 2, width, height });
    // On another line it would seem to speak of that one.
    let free = w.must ? tries[0] : undefined, least = Infinity;
    for (const t of tries) {
      if (t.cost >= least) break;
      const b = box(t.at);
      if (boxes.some((o) => meet(o, b, 2 / zoom))) continue;
      const cost = t.cost + grid.over(b, r.id) * 0.7;
      if (cost < least) [free, least] = [t, cost];
    }
    if (!free) continue;
    boxes.push(box(free.at));
    out.push({ id: w.id, text: w.text, x: free.at.x, y: free.at.y, must: w.must });
  }
  return out;
}
