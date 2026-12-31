// Where the items of one group stand on its platform: in layers, from what is
// called first to the stores.
import type { Kind } from "../model";
import { NOWHERE, onScreen, shrink } from "./pack";
import { UNIT } from "./geometry";
import { linkKey, type Item, type Line } from "./prepare";
import type { Form } from "./shapes";
import { COL } from "./grid";
import { height, width, type Spot } from "./world";

const STORES = new Set<Form>(["database", "cache", "queue", "search", "storage"]);
export const isStore = (i: Item) => STORES.has(i.form);
export const isEntry = (i: Item) => i.form === "proxy" || i.form === "web";
const FIRST: Partial<Record<Form, number>> = { proxy: 0, web: 1, process: 2, service: 3, worker: 4, collector: 5, identity: 6, observability: 7, mail: 8, admin: 9, job: 10, unknown: 11, search: 12, queue: 13, cache: 14, database: 15, storage: 16 };
const rank = (f: Form) => FIRST[f as Kind] ?? 11;
const byName = (a: Item, b: Item) => rank(a.form) - rank(b.form) || (a.name < b.name ? -1 : a.name > b.name ? 1 : a.id < b.id ? -1 : 1);
export const mean = (v: number[]) => v.reduce((s, x) => s + x, 0) / v.length;

/** The items of a group in layers, callers before what they call, stores last. */
export function layers(items: readonly Item[], lines: readonly Line[]): Item[][] {
  const at = new Map(items.map((i) => [i.id, i])), out = new Map<string, string[]>(), into = new Map<string, string[]>();
  for (const l of lines) {
    if (l.plumbing || !at.has(l.from) || !at.has(l.to) || l.from === l.to) continue;
    out.set(l.from, [...(out.get(l.from) ?? []), l.to]);
    into.set(l.to, [...(into.get(l.to) ?? []), l.from]);
  }
  const sorted = [...items].sort(byName), depth = new Map<string, number>();
  if (!out.size) {
    const first = sorted.filter(isEntry), last = sorted.filter(isStore), rest = sorted.filter((i) => !isEntry(i) && !isStore(i));
    return [first, rest, last].filter((l) => l.length);
  }
  // The longest way to each, over the calls that do not close a circle.
  const state = new Map<string, 1 | 2>(), order: string[] = [], back = new Set<string>();
  const visit = (root: string) => {
    const stack: [string, number][] = [[root, 0]];
    state.set(root, 1);
    while (stack.length) {
      const top = stack[stack.length - 1]!, next = out.get(top[0])?.[top[1]++];
      if (next === undefined) {
        state.set(top[0], 2);
        order.unshift(top[0]);
        stack.pop();
      } else if (state.get(next) === 1) back.add(linkKey(top[0], next));
      else if (!state.has(next)) {
        state.set(next, 1);
        stack.push([next, 0]);
      }
    }
  };
  for (const i of sorted) if (!into.has(i.id) && !state.has(i.id)) visit(i.id);
  for (const i of sorted) if (!state.has(i.id)) visit(i.id);
  const joined = (id: string) => out.has(id) || into.has(id);
  for (const id of order) {
    depth.set(id, depth.get(id) ?? 0);
    for (const to of out.get(id) ?? []) if (!back.has(linkKey(id, to))) depth.set(to, Math.max(depth.get(to) ?? 0, depth.get(id)! + 1));
  }
  const inner = items.filter((i) => joined(i.id) && !isStore(i));
  const last = inner.length ? Math.max(...inner.map((i) => depth.get(i.id)!)) + 1 : 0;
  for (const i of items) if (isStore(i)) depth.set(i.id, last);
  // A caller nobody calls stands next to what it calls, not out at the front.
  for (const i of inner) if (!into.has(i.id) && !isEntry(i)) depth.set(i.id, Math.max(0, Math.min(...out.get(i.id)!.map((t) => depth.get(t)!)) - 1));
  const size = new Map<number, number>();
  for (const i of inner) size.set(depth.get(i.id)!, (size.get(depth.get(i.id)!) ?? 0) + 1);
  for (const i of sorted) {
    if (joined(i.id) || isStore(i)) continue;
    let best = isEntry(i) ? 0 : Math.max(0, last - 1);
    if (!isEntry(i)) for (let d = 1; d < last; d++) if ((size.get(d) ?? 0) < (size.get(best) ?? 0)) best = d;
    depth.set(i.id, best);
    size.set(best, (size.get(best) ?? 0) + 1);
  }
  // A long chain folds rather than run off the map.
  const used = [...new Set(items.map((i) => depth.get(i.id)!))].sort((a, b) => a - b), most = Math.max(6, Math.ceil(Math.sqrt(items.length * 1.6)) + 2);
  const fold = (d: number) => { const k = used.indexOf(d); return used.length <= most ? k : Math.floor((k * most) / used.length); };
  const result: Item[][] = [];
  for (const i of sorted) (result[fold(depth.get(i.id)!)] ??= []).push(i);
  return result.filter(Boolean);
}

/** Orders each layer so that lines cross little, by the middle of its neighbours. */
function untangle(stack: Item[][], lines: readonly Line[]): Item[][] {
  const layer = new Map<string, number>(), near = new Map<string, string[]>();
  stack.forEach((l, k) => l.forEach((i) => layer.set(i.id, k)));
  const own = lines.filter((l) => !l.plumbing && layer.has(l.from) && layer.has(l.to) && layer.get(l.from) !== layer.get(l.to));
  for (const l of own) for (const [a, b] of [[l.from, l.to], [l.to, l.from]] as const) near.set(a, [...(near.get(a) ?? []), b]);
  const pos = new Map<string, number>(), number = (l: Item[]) => l.forEach((i, k) => pos.set(i.id, k - (l.length - 1) / 2));
  const crossings = () => {
    let n = 0;
    for (let i = 0; i < own.length; i++) for (let j = i + 1; j < own.length; j++) {
      const a = own[i]!, b = own[j]!;
      if (layer.get(a.from) === layer.get(b.from) && layer.get(a.to) === layer.get(b.to) && (pos.get(a.from)! - pos.get(b.from)!) * (pos.get(a.to)! - pos.get(b.to)!) < 0) n++;
    }
    return n;
  };
  let now = stack.map((l) => [...l]);
  now.forEach(number);
  let best = now, least = crossings();
  for (let sweep = 0; sweep < 8 && least; sweep++) {
    const order = now.map((_, k) => k);
    if (sweep % 2) order.reverse();
    now = [...now];
    for (const k of order) {
      const want = (i: Item) => (near.has(i.id) ? mean(near.get(i.id)!.map((n) => pos.get(n)!)) : pos.get(i.id)!);
      now[k] = now[k]!.map((i) => [want(i), i] as const).sort((a, b) => a[0] - b[0]).map(([, i]) => i);
      number(now[k]);
    }
    const n = crossings();
    if (n < least) [best, least] = [now, n];
  }
  return best;
}

/** Layers as columns of at most `rows`; `merge` puts two short ones together. */
function columnsOf(stack: readonly Item[][], rows: number, merge: boolean): Item[][] {
  const out: Item[][] = [];
  let double = false;
  for (const l of stack) {
    const last = out[out.length - 1];
    if (merge && !double && last && last.length + l.length <= rows) { last.push(...l); double = true; continue; }
    double = false;
    const many = Math.ceil(l.length / rows), each = Math.ceil(l.length / many);
    for (let k = 0; k < l.length; k += each) out.push(l.slice(k, k + each));
  }
  return out;
}

/** A place for every item of a group that has none yet, on a platform `wide`
 * times as wide as high; `alone` when it has the panel to itself. */
export function arrange(items: readonly Item[], lines: readonly Line[], wide: number, alone = false, col = COL): { spots: Record<string, Spot>; cols: number; rows: number } {
  // IDs are opaque strings supplied by the daemon, including "__proto__".
  const spots: Record<string, Spot> = Object.create(null);
  if (!items.length) return { spots, cols: 1, rows: 1 };
  const stack = untangle(layers(items, lines), lines), tallest = Math.max(...stack.map((l) => l.length), Math.ceil(Math.sqrt(items.length) * 1.4));
  // As many rows as give the platform a good shape on the screen.
  let rows = 1, columns = stack, least = Infinity;
  for (let r = 1; r <= tallest; r++) for (const merge of [false, true]) {
    const cols = columnsOf(stack, r, merge), w = width(cols.length, col), h = height(r), sw = w * 0.96, sh = h * 0.74;
    let cost = alone ? (shrink(onScreen(NOWHERE, { id: "", w, h }, { x: 0, y: 0 }), wide) / UNIT) ** 2 : sw * sh * (1 + 0.4 * Math.abs(Math.log(sw / sh / wide)));
    // Calls that run down a column are harder to follow, and a strip is no shape.
    if (merge) cost *= 1 + 0.35 * Math.max(0, stack.length - cols.length) / stack.length;
    if (r === 1 && cols.length > 5) cost *= 1.4;
    if (cost < least - 1e-6) [rows, columns, least] = [r, cols, cost];
  }
  const near = new Map<string, string[]>();
  for (const l of lines) if (!l.plumbing) for (const [a, b] of [[l.from, l.to], [l.to, l.from]] as const) near.set(a, [...(near.get(a) ?? []), b]);
  // The longest column first; the others then stand level with what they talk to.
  for (const c of columns.map((_, k) => k).sort((a, b) => columns[b]!.length - columns[a]!.length || a - b)) {
    const col = columns[c]!;
    let prev = -1;
    col.forEach((i, n) => {
      const seen = (near.get(i.id) ?? []).flatMap((x) => (spots[x] ? [spots[x].r] : []));
      const want = seen.length ? Math.round(mean(seen) - 0.01) : Math.floor((rows - col.length) / 2) + n;
      prev = Math.min(rows - col.length + n, Math.max(prev + 1, want));
      // A closed group has a single cube at 0,0 and needs no spot of its own.
      if (!i.members) spots[i.id] = { g: i.group, c, r: prev };
    });
  }
  return { spots, cols: columns.length, rows };
}
