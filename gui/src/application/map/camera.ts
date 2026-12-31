import { around, View, type Angle, type Box } from "./geometry";

/** Where the map is looked at from. `auto` keeps it fitted to the panel. */
export interface Camera extends Angle { x: number; y: number; zoom: number; auto: boolean }

/** The angle every map opens at. Chosen by measuring
 * seventeen angles, six samples, panels of 830x700 and 1280x800. Of the angles
 * where no name meets a block or another name this one draws the text largest,
 * and no line crosses a name or passes behind a block. A turn to the left lets
 * arrowheads arrive on the side of a block one can see. */
export const HOME: Angle = { yaw: -16, pitch: 44 };
export const FLAT: Angle = { yaw: 0, pitch: 90 };
/** Labels hang below their blocks, and fronts face the reader, only within these. */
export const LIMITS = { yaw: [-60, 60], pitch: [26, 90] } as const;
export const ZOOM = { least: 0.15, most: 2.5, fit: 1.25, /** The same with only a few containers. */ few: 1.7, /** Details never make the map smaller than this. */ read: 0.6 } as const;

const clamp = (v: number, a: number, b: number) => Math.max(a, Math.min(b, v));
export const limited = (a: Angle): Angle => ({ yaw: clamp(a.yaw, ...LIMITS.yaw), pitch: clamp(a.pitch, ...LIMITS.pitch) });
export const isFlat = (a: Angle): boolean => a.pitch > 80;

/** The viewport that shows `box` in a panel, or nothing while it has no size. */
export function fitted(box: Box, width: number, height: number, room = 14, most: number = ZOOM.fit): Viewport | undefined {
  if (width < 40 || height < 40 || !(box.width > 0) || !(box.height > 0)) return undefined;
  const zoom = clamp(Math.min((width - 2 * room) / box.width, (height - 2 * room) / box.height), ZOOM.least, most);
  return { zoom, x: width / 2 - (box.x + box.width / 2) * zoom, y: height / 2 - (box.y + box.height / 2) * zoom };
}

type Viewport = { x: number; y: number; zoom: number };
/** What a panel that got smaller has to show. */
export interface Focus { /** All of it, with room around it. */ must: readonly Box[]; /** As much of these as there is room for, the heavier ones first. */ near: readonly { box: Box; weight: number }[] }
/** Room around the block that must be seen, in pixels of the screen. The two ends
 * of a call have half of it: they are their own surroundings. */
export const AROUND = 60;

/** Where to look so that what is looked at can be seen and read: moved no farther
 * than needed, and made smaller only where that brings more of what belongs to it
 * into view. `corner` is what covers the map at its top left. */
export function revealed({ must, near }: Focus, from: Viewport, width: number, height: number, least: number = ZOOM.read, corner = { width: 0, height: 0 }): Viewport {
  const all = around(must.flatMap((b) => [b, { x: b.x + b.width, y: b.y + b.height }]));
  let zoom = Math.max(from.zoom, least);
  if (must.length) zoom = Math.max(Math.min(zoom, (width - 24) / all.width, (height - 24) / all.height), Math.min(zoom, least * 0.75));
  const zooms = must.length && near.length && zoom > least + 0.02 ? [zoom, (zoom + least) / 2, least] : [zoom];
  let best = { x: from.x, y: from.y, zoom }, most = -Infinity;
  for (const z of zooms) {
    // Where the corner of the map may be along one side, for all of it to have its room.
    const range = (at: number, size: number, panel: number): [number, number] => {
      const room = Math.min(must.length > 1 ? AROUND / 2 : AROUND, Math.max(8, (panel - size * z) / 2)), a = room - at * z, b = panel - room - (at + size) * z;
      return a <= b ? [a, b] : [(a + b) / 2, (a + b) / 2];
    };
    // The middle of the panel stays where it was when the zoom changes.
    const k = z / from.zoom, x0 = width / 2 - (width / 2 - from.x) * k, y0 = height / 2 - (height / 2 - from.y) * k;
    const steps = (now: number, r: [number, number] | undefined, reach: number) => {
      const [a, b] = r ?? [now - reach, now + reach], out = [Math.max(a, Math.min(b, now)), a, b];
      for (let v = a + 24; v < b; v += 24) out.push(v);
      return out;
    };
    /** How much of a box can be seen. Half a block says little; its name has to be there. */
    const seen = (b: Box, x: number, y: number) => {
      const l = b.x * z + x, t = b.y * z + y, w = Math.min(width - 6, l + b.width * z) - Math.max(6, l), h = Math.min(height - 6, t + b.height * z) - Math.max(6, t);
      const part = w > 0 && h > 0 ? (w * h) / (b.width * b.height * z * z) : 0;
      return part > 0.98 && !(l < corner.width && t < corner.height) ? 1 : part * 0.45;
    };
    const xs = steps(x0, must.length ? range(all.x, all.width, width) : undefined, width / 2), ys = steps(y0, must.length ? range(all.y, all.height, height) : undefined, height);
    for (const x of xs) for (const y of ys) {
      let worth = -Math.hypot(x - x0, y - y0) * 0.0016 - (zoom - z) * 3;
      for (const b of must) worth += 2 * seen(b, x, y);
      for (const { box, weight } of near) worth += weight * seen(box, x, y);
      if (worth > most) [most, best] = [worth, { x, y, zoom: z }];
    }
  }
  return best;
}

/** How wide a label may be, in the map's own pixels: a column, or more where the
 * next column's names stand clearly higher or lower and there are no second lines. */
export function labelWidth(view: View, zoom: number, single: boolean, col: number): number {
  const apart = Math.abs(view.at(col, 0).y), wide = Math.abs(view.at(col, 0).x);
  return Math.min(260, single && apart > type(zoom).name * 1.1 ? wide * 1.5 : wide - 2);
}

/** Text sizes in the map's own pixels at a zoom: small maps keep names
 * readable, and close up they do not shout. */
export function type(zoom: number): { name: number; note: number; title: number; mark: number } {
  const at = (small: number, normal: number, large: number) => (zoom < 1 ? small + (normal - small) * clamp((zoom - 0.45) / 0.45, 0, 1) : normal + (large - normal) * clamp((zoom - 1) / 1.2, 0, 1)) / zoom;
  return { name: at(10.5, 12.5, 15), note: at(9.5, 10.75, 12.5), title: at(11.5, 13, 15.5), mark: at(10, 12, 14) };
}
/** Zoom below which something is left out: what a thing is, so that only its port
 * stays; then that too; then names. What is wrong is said at every zoom, and a
 * block that is pointed at, selected or lit up keeps its name. */
export const FAR = { notes: 0.7, reasons: 0.56, names: 0.31 } as const;
export const farness = (zoom: number): 0 | 1 | 2 | 3 => (zoom < FAR.names ? 3 : zoom < FAR.reasons ? 2 : zoom < FAR.notes ? 1 : 0);
/** Zoom in steps, so that panning and most of zooming re-render nothing. */
export const zoomStep = (zoom: number): number => Math.round(Math.log(zoom) / Math.log(1.06));
export const zoomOf = (step: number): number => 1.06 ** step;

export const viewOf = (a: Angle): View => new View(a.yaw, a.pitch);
