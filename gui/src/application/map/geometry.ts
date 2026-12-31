// The map's space: x and y on the ground, z up, in units of one block's width.
// A camera turns that into pixels with a parallel projection, so flat art
// stays an affine transform and text never needs one.
export interface P { x: number; y: number }
export type V3 = readonly [x: number, y: number, z: number];

/** Pixels per unit, at zoom 1. */
export const UNIT = 64;
/** Half a block's width: every footprint fits in [-HALF, HALF]. */
export const HALF = 0.5;
const RAD = Math.PI / 180;

export interface Angle { yaw: number; pitch: number }

/** The parallel projection for a camera turned by `yaw`, looking down at `pitch`. */
export class View {
  private readonly c: number;
  private readonly s: number;
  private readonly up: number;
  private readonly z: number;
  constructor(readonly yaw: number, readonly pitch: number) {
    this.c = Math.cos(yaw * RAD);
    this.s = Math.sin(yaw * RAD);
    this.up = Math.sin(pitch * RAD);
    this.z = Math.cos(pitch * RAD);
  }
  at(x: number, y: number, z = 0): P {
    return { x: (x * this.c - y * this.s) * UNIT, y: ((x * this.s + y * this.c) * this.up - z * this.z) * UNIT };
  }
  /** The ground under a pixel. */
  ground(px: number, py: number): P {
    const a = px / UNIT, b = py / UNIT / this.up;
    return { x: a * this.c + b * this.s, y: b * this.c - a * this.s };
  }
  /** The image of the two ground-plane axes of another camera. While
   * turning, an entire set of ground paths can follow this one matrix. */
  groundFrom(from: View): readonly [number, number, number, number] {
    const u = from.ground(1, 0), v = from.ground(0, 1);
    const x = this.at(u.x, u.y), y = this.at(v.x, v.y);
    return [x.x, x.y, y.x, y.y];
  }
  /** How near something is: what is nearer is drawn over the rest. */
  near(x: number, y: number): number {
    return x * this.s + y * this.c;
  }
  /** A direction as the camera sees it: right, down the screen, towards it. */
  turn([x, y, z]: V3): V3 {
    const depth = x * this.s + y * this.c;
    return [x * this.c - y * this.s, depth * this.up - z * this.z, depth * this.z + z * this.up];
  }
  /** Lays art drawn in pixels on the plane through `o` with the axes `u` and `v`. */
  plane(o: V3, u: V3, v: V3, scale: number): string {
    const p = this.at(...o), a = this.at(...u), b = this.at(...v), k = scale / UNIT;
    return `matrix(${[a.x * k, a.y * k, b.x * k, b.y * k, p.x, p.y].map((n) => +n.toFixed(3)).join(" ")})`;
  }
}

/** A corner of an upright solid's outline, with the direction it faces. */
export interface Rim { x: number; y: number; nx: number; ny: number }

/** A convex outline with rounded corners. */
export function outline(corners: readonly P[], radius: number, steps = 4): Rim[] {
  const out: Rim[] = [], n = corners.length;
  corners.forEach((p, i) => {
    const a = corners[(i + n - 1) % n]!, b = corners[(i + 1) % n]!;
    const la = Math.hypot(a.x - p.x, a.y - p.y), lb = Math.hypot(b.x - p.x, b.y - p.y);
    const ax = (a.x - p.x) / la, ay = (a.y - p.y) / la, bx = (b.x - p.x) / lb, by = (b.y - p.y) / lb;
    const half = Math.acos(Math.max(-1, Math.min(1, ax * bx + ay * by))) / 2;
    const reach = Math.min(radius / Math.tan(half), la / 2, lb / 2), r = reach * Math.tan(half);
    const mx = ax + bx, my = ay + by, m = Math.hypot(mx, my) || 1, far = Math.hypot(reach, r);
    const cx = p.x + (mx / m) * far, cy = p.y + (my / m) * far;
    const from = Math.atan2(p.y + ay * reach - cy, p.x + ax * reach - cx);
    let sweep = Math.atan2(p.y + by * reach - cy, p.x + bx * reach - cx) - from;
    if (sweep > Math.PI) sweep -= 2 * Math.PI;
    if (sweep < -Math.PI) sweep += 2 * Math.PI;
    for (let k = 0; k <= steps; k++) {
      const t = from + (sweep * k) / steps;
      out.push({ x: cx + r * Math.cos(t), y: cy + r * Math.sin(t), nx: Math.cos(t), ny: Math.sin(t) });
    }
  });
  return out;
}

export const rect = (w: number, h: number, r: number, cx = 0, cy = 0, steps?: number): Rim[] =>
  outline([{ x: cx - w, y: cy - h }, { x: cx + w, y: cy - h }, { x: cx + w, y: cy + h }, { x: cx - w, y: cy + h }], r, steps);

export const disc = (r: number, cx = 0, cy = 0, n = 40): Rim[] =>
  Array.from({ length: n }, (_, i) => {
    const t = (i / n) * 2 * Math.PI, nx = Math.cos(t), ny = Math.sin(t);
    return { x: cx + r * nx, y: cy + r * ny, nx, ny };
  });

/** A regular outline with `n` sides, a corner pointing along x. */
export const ngon = (n: number, r: number, radius: number, turned = 0): Rim[] =>
  outline(Array.from({ length: n }, (_, i) => ({ x: r * Math.cos(((i + turned) / n) * 2 * Math.PI), y: r * Math.sin(((i + turned) / n) * 2 * Math.PI) })), radius);

export const grow = (ring: readonly Rim[], by: number): Rim[] => ring.map((p) => ({ ...p, x: p.x + p.nx * by, y: p.y + p.ny * by }));

export function hull(points: readonly P[]): P[] {
  const s = [...points].sort((a, b) => a.x - b.x || a.y - b.y);
  const half = (from: P[]) => {
    const out: P[] = [];
    for (const p of from) {
      while (out.length > 1) {
        const a = out[out.length - 2]!, b = out[out.length - 1]!;
        if ((b.x - a.x) * (p.y - a.y) - (b.y - a.y) * (p.x - a.x) > 0) break;
        out.pop();
      }
      out.push(p);
    }
    out.pop();
    return out;
  };
  return [...half(s), ...half(s.reverse())];
}

export const inside = (poly: readonly P[], x: number, y: number): boolean => {
  let on = false;
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const a = poly[i]!, b = poly[j]!;
    if (a.y > y !== b.y > y && x < ((b.x - a.x) * (y - a.y)) / (b.y - a.y) + a.x) on = !on;
  }
  return on;
};

const n1 = (v: number) => +v.toFixed(1);
export const path = (points: readonly P[], closed = true): string => (points.length ? `M${points.map((p) => `${n1(p.x)} ${n1(p.y)}`).join("L")}${closed ? "Z" : ""}` : "");

/** Whether two boxes share ground, with `room` between them. */
export const meet = (a: Box, b: Box, room = 0): boolean => a.x < b.x + b.width + room && b.x < a.x + a.width + room && a.y < b.y + b.height + room && b.y < a.y + a.height + room;
export interface Box { x: number; y: number; width: number; height: number }
export function around(points: readonly P[]): Box {
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const p of points) {
    x0 = Math.min(x0, p.x); y0 = Math.min(y0, p.y); x1 = Math.max(x1, p.x); y1 = Math.max(y1, p.y);
  }
  return points.length ? { x: x0, y: y0, width: x1 - x0, height: y1 - y0 } : { x: 0, y: 0, width: 0, height: 0 };
}
