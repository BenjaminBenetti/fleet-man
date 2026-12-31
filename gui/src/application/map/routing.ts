// Lines on the ground between blocks: right angles, no way through a block, its
// label, a title, or the ground a block hides from the camera a map opens with.
// Lines to the same target join up, as long as they do equally well: calls that
// fail come in by themselves. Others keep apart. A line that still holds is
// never touched, so an update cannot make the map jump.
import { fitWorld, labelBox, labelTop, titleBox } from "./boxes";
import { FLAT, HOME, labelWidth, type, viewOf } from "./camera";
import { HALF, hull, inside, type Box, type P, type View } from "./geometry";
import type { Plate, World } from "./world";
import type { Line } from "./prepare";
import { isFailing } from "../shared/words";

export const STEP = 0.25;
const MARGIN = 1.5;
/** Cells from a block's middle to its wall. */
const WALL = HALF / STEP;
/** What it costs to leave on the left, or arrive on the right. */
const BACKWARDS = 1.5;
const DIRS: readonly (readonly [number, number])[] = [[1, 0], [0, 1], [-1, 0], [0, -1]];
const enum Cell { block = 1, label = 2, hidden = 4, flat = 8, title = 16 }

/** `rev` changes when the way does; `cells` is the same way, step by step. */
export interface Route { id: string; from: string; to: string; points: P[]; rev: number; cells: readonly P[]; /** How many of them are where a line should not be: under a name, behind a block. */ bad: number }

/** Count visits in ground coordinates. The click targets and labels both
 * need to distinguish a shared stretch from a line's own cells. */
export function sharedCells(routes: Iterable<Route>): (p: P) => boolean {
  const seen = new Map<number, Map<number, number>>();
  for (const r of routes) for (const { x, y } of r.cells) {
    let col = seen.get(x);
    if (!col) seen.set(x, col = new Map());
    col.set(y, (col.get(y) ?? 0) + 1);
  }
  return ({ x, y }) => (seen.get(x)?.get(y) ?? 0) > 1;
}

/** A short connection can share its whole path with longer routes. Give
 * connections with the least space of their own first claim on shared parts
 * by drawing their transparent hit targets last. */
export function hitOrder(lines: readonly Line[], routes: ReadonlyMap<string, Route>, shared = sharedCells(routes.values())): Line[] {
  return lines.map((line) => {
    const cells = routes.get(line.id)!.cells;
    return { line, length: cells.length, free: cells.reduce((n, c) => n + Number(!shared(c)), 0) };
  })
    .sort((a, b) => b.free - a.free || b.length - a.length).map(({ line }) => line);
}
interface Kept extends Route { keys: Int32Array; grid: string; /** x1 y1 x2 y2 of its ends */ ends: string; /** Comes in beside the lines that do well. */ apart: boolean }

const HOME_VIEW = viewOf(HOME);
/** What a line keeps clear of below a block: how high, and half how wide. There
 * is always room for a short reason, so that no line moves when one comes up. */
const REASON = 62;
export const LABEL = {
  height: 44,
  half: (name: string, zoom: number, col: number): number => { const t = type(zoom); return Math.min(labelWidth(HOME_VIEW, zoom, zoom < 0.7, col) / 2, Math.max(REASON, (name.length * 0.56 * t.name + t.mark + 6 / zoom) / 2)); },
} as const;
/** About how large a map is drawn in the panel's usual size: small maps have
 * large names, and lines keep clear of those. In steps, so that a map that
 * grows a little keeps its lines. */
export function usualZoom(world: World): number {
  const z = fitWorld(world, HOME_VIEW, 830, 620)?.zoom ?? 1;
  return [1, 0.8, 0.65, 0.5, 0.4].find((s) => z >= s) ?? 0.33;
}

type Stamp = { i: number; j: number; mark: number }[];
function stamps(half: number): Stamp {
  const out: Stamp = [], home = HOME_VIEW, flat = viewOf(FLAT);
  const corners = [[-HALF, -HALF], [HALF, -HALF], [HALF, HALF], [-HALF, HALF]] as const;
  const behind = hull(corners.flatMap(([x, y]) => [home.at(x, y), home.at(x, y, 0.62)]));
  const label = (v: View, x: number, y: number, more: number) => { const p = v.at(x, y), top = labelTop(v); return Math.abs(p.x) < half + more && p.y > top - 4 && p.y < top + LABEL.height; };
  for (let j = -14; j <= 14; j++) for (let i = -14; i <= 14; i++) {
    const x = i * STEP, y = j * STEP, p = home.at(x, y);
    let mark = 0;
    if (Math.abs(i) <= WALL && Math.abs(j) <= WALL) mark = Cell.block;
    else {
      if (label(home, x, y, 3)) mark |= Cell.label;
      if (inside(behind, p.x, p.y - 1.5) || inside(behind, p.x, p.y + 1.5)) mark |= Cell.hidden;
      if (label(flat, x, y, 0)) mark |= Cell.flat;
    }
    if (mark) out.push({ i, j, mark });
  }
  return out;
}
const STAMPS = new Map<number, Stamp>();
function stampOf(name: string, zoom: number, col: number): Stamp {
  const half = 8 * Math.round(LABEL.half(name, zoom, col) / 8), known = STAMPS.get(half), out = known ?? stamps(half);
  if (!known) STAMPS.set(half, out);
  return out;
}

/** Numbers that must survive between calls live here, so nothing is allocated for each line. */
class Heap {
  private keys = new Float32Array(1024);
  private values = new Int32Array(1024);
  size = 0;
  push(key: number, value: number) {
    if (this.size === this.keys.length) {
      const k = new Float32Array(this.size * 2), v = new Int32Array(this.size * 2);
      k.set(this.keys); v.set(this.values);
      this.keys = k; this.values = v;
    }
    let i = this.size++;
    while (i) {
      const up = (i - 1) >> 1;
      if (this.keys[up]! <= key) break;
      this.keys[i] = this.keys[up]!; this.values[i] = this.values[up]!;
      i = up;
    }
    this.keys[i] = key; this.values[i] = value;
  }
  pop(): number {
    const top = this.values[0]!, key = this.keys[--this.size]!, value = this.values[this.size]!;
    let i = 0;
    for (;;) {
      let next = 2 * i + 1;
      if (next >= this.size) break;
      if (next + 1 < this.size && this.keys[next + 1]! < this.keys[next]!) next++;
      if (this.keys[next]! >= key) break;
      this.keys[i] = this.keys[next]!; this.values[i] = this.values[next]!;
      i = next;
    }
    this.keys[i] = key; this.values[i] = value;
    return top;
  }
}

/** How many cells more of a line may lie under a label before it is worked out again. */
const SLACK = 2;

/** Locations, obstacles and directions identify a layout whose routes can
 * be reused through new samples. Failure lanes are checked separately. */
export function routingKey(world: World, lines: readonly Line[]): string {
  return JSON.stringify([
    world.x, world.y, world.w, world.h, world.col, world.beside, world.plates,
    world.nodes.map(({ item: i, x, y }) => [i.id, x, y, i.group, i.name, i.form, i.state, i.trouble, i.slices, i.cubes]),
    lines.map((l) => [l.id, l.source]),
  ]);
}

/** Keeps the routes of one map from one snapshot to the next. */
export class Router {
  private readonly kept = new Map<string, Kept>();
  private rev = 0;
  /** How many lines the last call had to work out, and how many it left for the next. */
  routed = 0;
  left = 0;

  /** Works out what is missing. After `budget` ms it stops and says how many are
   * `left`: calling it again goes on from there. */
  route(world: World, lines: readonly Line[], budget = Infinity): Route[] {
    this.routed = this.left = 0;
    if (!lines.length) return [];
    const grid = new Grid(world, lines), out = new Map<string, Kept>(), wanted: Line[] = [], start = performance.now(), now = new Map<string, boolean>();
    for (const l of lines) {
      if (!world.at.has(l.from) || !world.at.has(l.to)) continue;
      const kept = this.kept.get(l.id);
      const old = kept && kept.ends === ends(world, l) ? grid.align(kept) : undefined;
      now.set(l.id, isFailing(l));
      if (old && grid.bad(old) <= old.bad + SLACK) out.set(l.id, old);
      else wanted.push(l);
    }
    // A line that began to fail, or stopped to, leaves those it does not belong
    // to any more. Apart from the others it may stay.
    for (const l of lines) {
      const old = out.get(l.id), fails = now.get(l.id);
      if (old && old.apart !== fails && lines.some((o) => o !== l && (o.to === l.to || o.from === l.from) && now.get(o.id) !== fails && share(old, out.get(o.id)))) { out.delete(l.id); wanted.push(l); }
    }
    for (const r of out.values()) grid.use(r);
    const length = (l: Line) => { const a = world.at.get(l.from)!, b = world.at.get(l.to)!; return Math.abs(a.x - b.x) + Math.abs(a.y - b.y); };
    // The short ones first: they have the least choice. What was only declared
    // makes way for what was seen.
    wanted.sort((a, b) => Number(a.source === "declared") - Number(b.source === "declared") || length(a) - length(b) || (a.id < b.id ? -1 : 1));
    for (const [i, l] of wanted.entries()) {
      if (i && performance.now() - start > budget) { this.left = wanted.length - i; break; }
      const r = grid.find(l, now.get(l.id)!);
      this.routed++;
      if (!r) continue;
      r.rev = ++this.rev;
      out.set(l.id, r);
      grid.use(r);
    }
    // A line that is not asked for now, as on a quiet map, is kept for the next time.
    if (this.kept.size > 2000) this.kept.clear();
    for (const [id, r] of out) this.kept.set(id, r);
    return lines.flatMap((l) => out.get(l.id) ?? []);
  }
}
const ends = (w: World, l: { from: string; to: string }) => { const a = w.at.get(l.from)!, b = w.at.get(l.to)!; return `${a.x} ${a.y} ${b.x} ${b.y}`; };
/** Whether two run along the same way for more than a corner. */
function share(a: Kept, b: Kept | undefined): boolean {
  if (!b) return false;
  const cells = new Set(b.keys);
  let n = 0;
  for (const k of a.keys) if (cells.has(k) && ++n > 3) return true;
  return false;
}
/** What a title is given room for. Its real counts change with the states, and no
 * line may move for that. */
const USUAL: NonNullable<Plate["title"]>["counts"] = [{ state: "running", many: 9 }, { state: "running", many: 9 }];
const lane = (to: string, apart: boolean) => (apart ? `${to}\nfailing` : to);

class Grid {
  private readonly w: number;
  private readonly h: number;
  private readonly grid: string;
  private readonly marks: Uint8Array;
  /** The platform a cell is on; 0 for the streets. */
  private readonly plate: Uint16Array;
  /** Whose lines run through a cell, across and along: 0 none, else a number for the target and the source. */
  private readonly target: [Int32Array, Int32Array];
  private readonly source: [Int32Array, Int32Array];
  private readonly number = new Map<string, number>();
  /** The lanes of calls that fail: others do not join them, even from the same block. */
  private readonly failing = new Set<number>();
  // What was found for one line; `seen` says which numbers are of this one.
  private readonly cost: Float32Array;
  private readonly from: Int32Array;
  private readonly seen: Uint32Array;
  private search = 0;
  private readonly heap = new Heap();

  private readonly calls = new Set<string>();
  private readonly called = new Set<string>();
  private readonly plateOf = new Map<string, number>();

  constructor(private readonly world: World, lines: readonly Line[]) {
    for (const l of lines) { this.calls.add(l.from); this.called.add(l.to); }
    this.w = Math.ceil((world.w + 2 * MARGIN) / STEP) + 1;
    this.h = Math.ceil((world.h + 2 * MARGIN) / STEP) + 1;
    this.grid = `${world.x} ${world.y} ${this.w} ${this.h}`;
    const n = this.w * this.h;
    this.marks = new Uint8Array(n);
    this.plate = new Uint16Array(n);
    this.target = [new Int32Array(n), new Int32Array(n)];
    this.source = [new Int32Array(n), new Int32Array(n)];
    this.cost = new Float32Array(n * 4);
    this.from = new Int32Array(n * 4);
    this.seen = new Uint32Array(n * 4);
    const zoom = usualZoom(world);
    for (const p of world.nodes) {
      const ci = this.col(p.x), cj = this.row(p.y);
      for (const s of stampOf(p.item.name, zoom, world.col)) if (!world.beside || s.mark & (Cell.block | Cell.hidden)) this.mark(ci + s.i, cj + s.j, s.mark & ~(world.beside ? Cell.label | Cell.flat : 0));
      if (world.beside) this.stamp(labelBox(p, world, HOME_VIEW, 1), p.x, p.y, Cell.label);
    }
    world.plates.forEach((p, k) => {
      this.plateOf.set(p.id, k + 1);
      for (let j = this.row(p.y); j <= this.row(p.y + p.h); j++) for (let i = this.col(p.x); i <= this.col(p.x + p.w); i++) if (i >= 0 && j >= 0 && i < this.w && j < this.h) this.plate[j * this.w + i] = k + 1;
      const t = titleBox(p.title ? { ...p, title: { ...p.title, counts: USUAL } } : p, world.nodes, HOME_VIEW, zoom);
      if (t) this.stamp(t, p.x, p.y, Cell.title);
    });
  }

  /** Marks what lies under a box of the picture, `x` and `y` being near it. */
  private stamp(b: Box, x: number, y: number, mark: Cell) {
    for (let i = this.col(x) - 6; i < this.col(x) + 32; i++) for (let j = this.row(y) - 10; j < this.row(y) + 14; j++) {
      const q = HOME_VIEW.at((i * STEP) - MARGIN + this.world.x, j * STEP - MARGIN + this.world.y);
      if (q.x > b.x - 4 && q.x < b.x + b.width + 4 && q.y > b.y - 3 && q.y < b.y + b.height + 3) this.mark(i, j, mark);
    }
  }
  private mark(i: number, j: number, mark: number) { if (i >= 0 && j >= 0 && i < this.w && j < this.h) this.marks[j * this.w + i]! |= mark; }
  private col(x: number) { return Math.round((x - this.world.x + MARGIN) / STEP); }
  private row(y: number) { return Math.round((y - this.world.y + MARGIN) / STEP); }
  private id(name: string) { let n = this.number.get(name); if (!n) this.number.set(name, (n = this.number.size + 1)); return n; }

  /** A new group can change the grid's width or origin without moving either
   * end of a line. Its points are still useful, its array offsets are not. */
  align(r: Kept): Kept | undefined {
    if (r.grid === this.grid) return r;
    const keys = new Int32Array(r.cells.length);
    for (const [k, p] of r.cells.entries()) {
      const i = this.col(p.x), j = this.row(p.y);
      if (i < 0 || j < 0 || i >= this.w || j >= this.h) return undefined;
      keys[k] = j * this.w + i;
    }
    return { ...r, keys, grid: this.grid };
  }

  /** How many of a route's cells are where a line should not be. */
  bad(r: Kept): number {
    let n = 0;
    const a = this.world.at.get(r.from)!, b = this.world.at.get(r.to)!;
    for (const k of r.keys) {
      const m = this.marks[k];
      if (m === undefined) return Infinity;
      if (!(m & (Cell.block | Cell.label | Cell.hidden | Cell.title))) continue;
      const i = k % this.w, j = (k - i) / this.w;
      if (m & Cell.block && !this.within(a, i, j) && !this.within(b, i, j)) return Infinity;
      n++;
    }
    return n;
  }
  private within(p: P, i: number, j: number) { return Math.abs(i - this.col(p.x)) <= WALL && Math.abs(j - this.row(p.y)) <= WALL; }

  use(r: Kept): void {
    const t = this.id(lane(r.to, r.apart)), s = this.id(`from ${r.from}`);
    if (r.apart) this.failing.add(t);
    for (let n = 1; n < r.keys.length; n++) {
      const a = r.keys[n - 1]!, b = r.keys[n]!, along = Math.abs(b - a) === 1 ? 0 : 1;
      this.target[along][a] = this.target[along][b] = t;
      this.source[along][a] = this.source[along][b] = s;
    }
  }

  find(line: Line, apart: boolean): Kept | undefined {
    const { w, h, marks, cost, from, seen, heap, plate } = this, a = this.world.at.get(line.from)!, b = this.world.at.get(line.to)!, now = ++this.search;
    const t = this.id(lane(line.to, apart)), s = this.id(`from ${line.from}`), home = this.plateOf.get(a.item.group) ?? 0, there = this.plateOf.get(b.item.group) ?? 0;
    const ai = this.col(a.x), aj = this.row(a.y), bi = this.col(b.x), bj = this.row(b.y);
    heap.size = 0;
    // From the same block, and going as well or as badly.
    const kin = (lane: number, by: number) => by === s && this.failing.has(lane) === apart;
    const cheapest = STEP * 0.8;
    const guess = (i: number, j: number) => Math.max(0, Math.abs(i - bi) - WALL, 0) * cheapest + Math.max(0, Math.abs(j - bj) - 1) * cheapest;
    const start = (i: number, j: number, d: number, c: number) => {
      const k = j * w + i, n = k * 4 + d;
      // A way out that another line comes in by is taken.
      if (this.target[0][k] && !kin(this.target[0][k]!, this.source[0][k]!)) c += this.source[0][k] === s ? 1.2 : 3;
      if (seen[n] !== now || c < cost[n]!) { seen[n] = now; from[n] = -1; cost[n] = c; heap.push(c + guess(i, j), n); }
    };
    // Out on the right, in on the left; the other way round when that is shorter
    // by far, and rather not where lines of the other kind come and go. To one
    // right above or below it is a short way round on the right.
    const column = Math.abs(a.x - b.x) < STEP / 2, outLeft = BACKWARDS + (this.called.has(line.from) ? 2 : 0), inRight = column ? 0.2 : BACKWARDS + (this.calls.has(line.to) ? 2 : 0);
    for (const [off, c] of [[0, 0], [1, 0.35], [-1, 0.35]] as const) {
      start(ai + WALL, aj + off, 0, c);
      start(ai - WALL, aj + off, 2, c + outLeft);
    }
    let end = -1;
    while (heap.size) {
      const n = heap.pop(), d = n % 4, k = (n - d) / 4, i = k % w, j = (k - i) / w, here = cost[n]!;
      if (Math.abs(j - bj) <= 1 && ((d === 0 && i === bi - WALL) || (d === 2 && i === bi + WALL))) { end = n; break; }
      for (let nd = 0; nd < 4; nd++) {
        if ((nd + 2) % 4 === d) continue;
        const ni = i + DIRS[nd]![0], nj = j + DIRS[nd]![1];
        if (ni < 0 || nj < 0 || ni >= w || nj >= h) continue;
        const nk = nj * w + ni, m = marks[nk]!, last = nd % 2 === 0 && Math.abs(nj - bj) <= 1 && ni === (nd === 0 ? bi - WALL : bi + WALL);
        if (m & Cell.block && !last) continue;
        let c = STEP;
        if (nd !== d) c += 1.1;
        if (last) c += (nj === bj ? 0 : 0.35) + (nd === 0 ? 0 : inRight) + (this.target[0][nk] && this.target[0][nk] !== t ? 8 : 0);
        else {
          // The ground beside the two ends is theirs to cross.
          const near = Math.abs(nj - aj) <= 1 && Math.abs(ni - ai) <= WALL + 2 || Math.abs(nj - bj) <= 1 && Math.abs(ni - bi) <= WALL + 2;
          if (m & Cell.label) c += 4;
          if (m & Cell.title) c += 5;
          if (m & Cell.hidden && !near) c += 6;
          if (m & Cell.flat) c += 0.9;
          // Rather through a street than over a platform it has nothing to do
          // with, and a call within a group stays on its platform.
          const on = plate[nk]!;
          if (on && on !== home && on !== there) c += 0.3;
          else if (!on && home && home === there) c += 0.2;
        }
        const along = nd % 2 as 0 | 1, over = (1 - along) as 0 | 1;
        const same = this.target[along][nk]!, other = this.target[over][nk]!;
        if (same) c += same === t ? -0.05 : kin(same, this.source[along][nk]!) ? 0 : this.failing.has(same) !== apart ? 4 : 1.6;
        else if (other && other !== t && this.source[over][nk] !== s) c += 0.7;
        else if (this.beside(nk, along, t, s)) c += 0.12;
        const total = here + c, nn = nk * 4 + nd;
        if (seen[nn] === now && total + 1e-5 >= cost[nn]!) continue;
        seen[nn] = now;
        cost[nn] = total;
        from[nn] = n;
        heap.push(total + guess(ni, nj), nn);
      }
    }
    if (end < 0) return undefined;
    const keys: number[] = [];
    for (let n = end; n >= 0; n = from[n]!) keys.push((n - (n % 4)) / 4);
    keys.reverse();
    const cells = keys.map((k) => this.at(k));
    const points = cells.filter((p, n) => { const q = cells[n - 1], r = cells[n + 1]; return !q || !r || (p.x - q.x) * (r.y - p.y) !== (p.y - q.y) * (r.x - p.x); });
    const r: Kept = { id: line.id, from: line.from, to: line.to, keys: Int32Array.from(keys), grid: this.grid, cells, points, ends: ends(this.world, line), bad: 0, rev: 0, apart };
    r.bad = this.bad(r);
    return r;
  }
  private at(k: number): P { return { x: (k % this.w) * STEP - MARGIN + this.world.x, y: Math.floor(k / this.w) * STEP - MARGIN + this.world.y }; }
  /** Whether another line runs right next to a cell. */
  private beside(k: number, along: 0 | 1, t: number, s: number): boolean {
    const d = along ? 1 : this.w, line = this.target[along], by = this.source[along], a = line[k - d], b = line[k + d];
    return (!!a && a !== t && by[k - d] !== s) || (!!b && b !== t && by[k + d] !== s);
  }
}

/** Where two lines that have nothing to do with each other cross: there the
 * upper one gets a short edge in the colour of the ground, so that one sees
 * which goes where. `over(a, b)` says whether a is drawn over b. */
export function crossings(routes: readonly Route[], over: (a: Route, b: Route) => boolean): { route: Route; at: P; along: 0 | 1 }[] {
  const flat: { r: Route; y: number; a: number; b: number }[] = [], steep = new Map<number, { r: Route; a: number; b: number }[]>(), out: { route: Route; at: P; along: 0 | 1 }[] = [];
  for (const r of routes) for (let i = 1; i < r.points.length; i++) {
    const p = r.points[i - 1]!, q = r.points[i]!;
    if (p.y === q.y) flat.push({ r, y: p.y, a: Math.min(p.x, q.x), b: Math.max(p.x, q.x) });
    else { const s = { r, a: Math.min(p.y, q.y), b: Math.max(p.y, q.y) }, at = steep.get(p.x); if (at) at.push(s); else steep.set(p.x, [s]); }
  }
  for (const f of flat) for (const [x, all] of steep) {
    if (x <= f.a || x >= f.b) continue;
    for (const s of all) {
      if (f.y <= s.a || f.y >= s.b || f.r.to === s.r.to || f.r.from === s.r.from) continue;
      const top = over(f.r, s.r);
      out.push({ route: top ? f.r : s.r, at: { x, y: f.y }, along: top ? 0 : 1 });
    }
  }
  return out;
}

/** A route as an SVG path from a camera, its corners rounded. A parallel
 * projection keeps a quadratic curve one, so this is exact. */
export function trace(points: readonly P[], view: View, radius = 0.3): string {
  const at = (x: number, y: number) => { const p = view.at(x, y); return `${p.x.toFixed(1)} ${p.y.toFixed(1)}`; };
  let d = `M${at(points[0]!.x, points[0]!.y)}`;
  for (let i = 1; i < points.length - 1; i++) {
    const [s, t] = corner(points, i, radius);
    d += `L${at(s.x, s.y)}Q${at(points[i]!.x, points[i]!.y)} ${at(t.x, t.y)}`;
  }
  const last = points[points.length - 1]!;
  return `${d}L${at(last.x, last.y)}`;
}
function corner(points: readonly P[], i: number, radius: number): [P, P] {
  const p = points[i]!, a = points[i - 1]!, b = points[i + 1]!, la = Math.hypot(a.x - p.x, a.y - p.y), lb = Math.hypot(b.x - p.x, b.y - p.y), r = Math.min(radius, la / 2, lb / 2);
  return [{ x: p.x + ((a.x - p.x) / la) * r, y: p.y + ((a.y - p.y) / la) * r }, { x: p.x + ((b.x - p.x) / lb) * r, y: p.y + ((b.y - p.y) / lb) * r }];
}
/** The same way as straight pieces, for what travels along it. */
export function pieces(points: readonly P[], radius = 0.3): P[] {
  const out = [points[0]!];
  for (let i = 1; i < points.length - 1; i++) {
    const [s, t] = corner(points, i, radius), p = points[i]!;
    out.push(s, { x: (s.x + 2 * p.x + t.x) / 4, y: (s.y + 2 * p.y + t.y) / 4 }, t);
  }
  out.push(points[points.length - 1]!);
  return out;
}
export const lengthOf = (p: readonly P[]): number => p.slice(1).reduce((s, q, i) => s + Math.hypot(q.x - p[i]!.x, q.y - p[i]!.y), 0);
