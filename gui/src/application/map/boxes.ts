// How much of the picture everything takes, in the map's own pixels: what the
// lines and the words on them keep clear of, and what a panel has to show.
import { causeOf, gist, noteOf } from "../shared/words";
import { FAR, fitted, labelWidth, type } from "./camera";
import { around, HALF, type Box, type P, type View } from "./geometry";
import type { Item } from "./prepare";
import { STRIP } from "./grid";
import { solidOf } from "./shapes";
import type { Placed, Plate, World } from "./world";

/** About how wide a letter of the app's font is, of its size. */
const LETTER = 0.56;
const words = (text: string, size: number) => text.length * LETTER * size;

/** Where a label starts, below the middle of its block. */
export const labelTop = (view: View): number => (view.pitch > 80 ? view.at(0, HALF).y + 6 : Math.max(view.at(HALF * 0.86, HALF * 0.86).y, view.at(-HALF * 0.86, HALF * 0.86).y)) + 7;

/** What stands under a name at a zoom: what is wrong always does. */
export function noteAt(i: Item, zoom: number): string | undefined {
  if (i.members) return gist(i.members);
  const n = noteOf(i.node!, i.trouble);
  if (i.trouble || i.state === "stopped" || i.state === "failing" || i.state === "unhealthy") return i.trouble === "called" && zoom < FAR.notes ? causeOf(i.node!) : n.text;
  return zoom >= FAR.notes ? n.text : zoom >= FAR.reasons ? n.port : undefined;
}

/** How wide a label may be, and where one that stands beside its block starts. */
export const roomFor = (world: World, view: View, zoom: number): number => (world.beside ? view.at(STRIP.w - STRIP.x - 0.8, 0).x : labelWidth(view, zoom, zoom < FAR.notes, world.col));
export const ASIDE = 46, ASIDE_UP = 8;

export const hasFlag = (item: Item, failed: boolean) => failed || (item.form !== "group" && !!(item.trouble || item.state === "stopped"));
export const flagCorner = (item: Item, view: View) => view.at(HALF * 0.8, -HALF * 0.8, solidOf(item, view.pitch).height);

export function labelBox({ item, x, y }: Placed, world: World, view: View, zoom: number): Box {
  const t = type(zoom), p = view.at(x, y), note = noteAt(item, zoom), wide = roomFor(world, view, zoom);
  const width = Math.min(wide, Math.max(words(item.name, t.name) + (item.form === "external" || item.state === "running" ? 0 : t.mark + 4 / zoom), note ? words(note, t.note) : 0) + 6 / zoom);
  const height = t.name * 1.3 + (note ? t.note * 1.25 : 0) + 2;
  return world.beside ? { x: p.x + ASIDE, y: p.y - ASIDE_UP - height / 2, width, height } : { x: p.x - width / 2, y: p.y + labelTop(view), width, height };
}

/** A parallel projection shifts the top of the block straight up from
 * its footprint. Get the bounds directly, without sorting all its corners. */
export function bodyBox({ item, x, y }: Placed, view: View): Box {
  const s = solidOf(item, view.pitch), top = view.at(0, 0, s.height).y;
  const foot = around(s.foot.map((p) => view.at(x + p.x, y + p.y)));
  return { ...foot, y: foot.y + top, height: foot.height - top };
}

/** A block with its ring, its flag and its label. */
export function reach(n: Placed, world: World, view: View, zoom: number): Box {
  const b = bodyBox(n, view), l = labelBox(n, world, view, zoom), x = Math.min(b.x - 12, l.x), y = Math.min(b.y - 14, l.y);
  return { x, y, width: Math.max(b.x + b.width + 14, l.x + l.width) - x, height: Math.max(b.y + b.height + 8, l.y + l.height) - y };
}

/** A title stands upright on the back left corner of its platform. Where a block
 * is in its way it goes a little higher, then says less, then goes higher still:
 * the name is always there. */
const RAISE = 14, HIGHER = 40;
export interface Title extends Box { /** How many of the counts there is room for. */ counts: number }
export function titleBox(p: Plate, nodes: readonly Placed[], view: View, zoom: number): Title | undefined {
  if (!p.title) return undefined;
  const t = type(zoom), at = view.at(p.x, p.y), height = t.title * 1.35 + 3 / zoom, x = at.x - 2, low = at.y - 3, all = p.title.counts;
  const wide = (counts: number) => t.title + 18 / zoom + words(p.title!.name, t.title) * 1.04 + all.slice(0, counts).reduce((s, c) => s + t.note * 0.95 + 9 / zoom + words(String(c.many), t.note) * 1.1, 0);
  const there = nodes.flatMap((n) => { if (n.item.group !== p.id) return []; const b = bodyBox(n, view); return b.x + b.width > x && b.x < x + wide(all.length) ? [b] : []; });
  const place = (counts: number, most: number): Title | undefined => {
    const width = wide(counts);
    let bottom = low;
    for (const b of there) if (b.x < x + width && b.y < bottom + 2 && b.y + b.height > bottom - height) bottom = Math.min(bottom, b.y - 4);
    return low - bottom <= most ? { x, y: bottom - height, width, height, counts } : undefined;
  };
  const bad = all.filter((c) => c.state === "failing" || c.state === "unhealthy").length;
  for (let n = all.length; n >= bad; n--) { const box = place(n, RAISE); if (box) return box; }
  return place(bad, HIGHER) ?? place(0, Infinity);
}

/** What the picture takes up: platforms with their titles, blocks with their
 * labels, and the lines (`ways`). */
export function extent(world: World, view: View, ways: Iterable<{ points: readonly P[] }> = [], zoom = 0.8): Box {
  const points: P[] = [], add = (b: Box) => points.push({ x: b.x, y: b.y }, { x: b.x + b.width, y: b.y + b.height });
  for (const p of world.plates) {
    for (const [x, y] of [[p.x, p.y], [p.x + p.w, p.y], [p.x, p.y + p.h], [p.x + p.w, p.y + p.h]] as const) points.push(view.at(x, y));
    const low = view.at(p.x + p.w, p.y + p.h, -0.14), title = titleBox(p, world.nodes, view, zoom);
    points.push({ x: low.x, y: low.y + 2 });
    if (title) add(title);
  }
  for (const n of world.nodes) { add(labelBox(n, world, view, zoom)); add(bodyBox(n, view)); }
  for (const r of ways) for (const p of r.points) points.push(view.at(p.x, p.y));
  return around(points);
}

/** What the tools at the top left take, with some air. */
export const TOOLS = { width: 164, height: 48 };
/** The viewport that shows a whole map. Words take more room on a map that is
 * drawn small, so its zoom is worked out twice. `corner` is what stands on the
 * map at its top left: no title and no block goes under it. */
export function fitWorld(world: World, view: View, width: number, height: number, ways: Iterable<{ points: readonly P[] }> = [], most?: number, corner?: { width: number; height: number }) {
  const all = [...ways], once = fitted(extent(world, view, all), width, height, undefined, most), box = once && extent(world, view, all, once.zoom), v = box && fitted(box, width, height, undefined, most);
  if (!v || !corner) return v;
  const { zoom } = v, there = world.plates.flatMap((p): Box[] => { const t = titleBox(p, world.nodes, view, zoom); return t ? [t] : []; }).concat(world.nodes.map((n) => reach(n, world, view, zoom)));
  const under = there.reduce((most, b) => (b.x * zoom + v.x < corner.width ? Math.max(most, corner.height - b.y * zoom - v.y) : most), 0);
  if (under <= 0) return v;
  if (under <= height - 6 - (box.y + box.height) * zoom - v.y) return { ...v, y: v.y + under };
  const less = fitted(box, width, height - corner.height + 8, undefined, most);
  return less && { ...less, y: less.y + corner.height - 8 };
}
