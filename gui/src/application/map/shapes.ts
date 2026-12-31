// One solid per kind of thing, and its state in its form: built up, half there,
// flat, or only a footprint. Pure geometry; the colours are in style.css.
import type { Kind } from "../model";
import type { Sign, State } from "../shared/words";
import { disc, grow, hull, ngon, outline, path, rect, type P, type Rim, type V3, type View } from "./geometry";

/** A collapsed group is drawn like a node. */
export type Form = Kind | "group";

interface Ink { points: V3[]; closed?: boolean; look?: "deck" | "dot" }
/** What a part is tinted with, or "off": only an outline. */
export type Tone = "warning" | "danger" | "off";
const TONE: Partial<Record<Sign, Tone>> = { failing: "danger", unhealthy: "warning", stopped: "off", absent: "off" };
type Part = { ghost?: boolean; tone?: Tone; ink?: Ink[] } & (
  | { is: "upright"; ring: readonly Rim[]; from: number; to: number; /** The outline at the top, when it tapers. */ top?: readonly Rim[] }
  | { is: "plank"; front: V3[]; back: V3[]; normal: V3 }
  | { is: "faces"; faces: { points: V3[]; normal: V3 }[] }
  | { is: "tube"; reach: number; radius: number; rings: number[] }
);
/** Where the product's mark goes: the middle of a flat piece and its axes. */
interface Spot { at: V3; u: V3; v: V3; size: number }
export interface Solid { parts: Part[]; foot: readonly Rim[]; height: number; glyph: Spot }

const BOX = rect(0.5, 0.5, 0.15), PLAIN = rect(0.48, 0.48, 0.025), HEX = ngon(6, 0.57, 0.07), OCT = ngon(8, 0.54, 0.05, 0.5), DRUM = disc(0.5);
const WIDE = rect(0.5, 0.36, 0.08), GATE = rect(0.52, 0.34, 0.05), LYING = rect(0.58, 0.3, 0.1), LETTER = rect(0.52, 0.4, 0.05);
const SHIELD = outline([{ x: -0.44, y: -0.44 }, { x: 0.44, y: -0.44 }, { x: 0.45, y: 0.06 }, { x: 0, y: 0.56 }, { x: -0.45, y: 0.06 }], 0.12);
const DESK = rect(0.5, 0.42, 0.04), CLOUD = rect(0.47, 0.47, 0.2);

export const FOOT: Record<Form, readonly Rim[]> = {
  service: BOX, unknown: PLAIN, worker: HEX, job: HEX, web: WIDE, proxy: GATE, database: DRUM, cache: DRUM, queue: LYING, search: OCT,
  storage: DRUM, observability: DESK, collector: DRUM, identity: SHIELD, mail: LETTER, admin: WIDE, process: WIDE, external: CLOUD, group: BOX,
};
export const isForm = (kind: string): kind is Form => Object.hasOwn(FOOT, kind);
const SLAB = 0.1;

const upright = (ring: readonly Rim[], from: number, to: number, more: { top?: readonly Rim[]; ink?: Ink[] } = {}): Part => ({ is: "upright", ring, from, to, ...more });
const lid = (z: number, size = 0.62): Spot => ({ at: [0, 0, z], u: [1, 0, 0], v: [0, 1, 0], size });
const ringAt = (ring: readonly Rim[], z: number): V3[] => ring.map((p) => [p.x, p.y, z]);

/** A thin upright board that leans back as one looks at it from higher up, so
 * that its face is always readable; from straight above it lies flat. */
function board(w: number, h: number, thick: number, lift: number, base: number, lean: number) {
  const sin = Math.sin(lean), cos = Math.cos(lean), y0 = base + (sin * h) / 2;
  const at = (x: number, up: number, out: number): V3 => [x, y0 - up * sin + out * cos, lift + up * cos + out * sin];
  const face = rect(w, h / 2, 0.07).map((p) => [p.x, h / 2 - p.y] as const);
  const front = face.map(([x, up]) => at(x, up, thick / 2));
  const line = (x0: number, x1: number, up: number): V3[] => [at(x0, up, thick / 2), at(x1, up, thick / 2)];
  const dot = (x: number, up: number): V3[] => disc(0.022, 0, 0, 8).map((p) => at(x + p.x, up + p.y, thick / 2));
  const part = (ink: Ink[]): Part => ({ is: "plank", front, back: face.map(([x, up]) => at(x, up, -thick / 2)), normal: [0, cos, sin], ink });
  const spot = (up: number, size: number): Spot => ({ at: at(0, up, thick / 2), u: [1, 0, 0], v: [0, sin, -cos], size });
  return { part, line, dot, spot, height: lift + h * cos };
}

function full(form: Form, lean: number, above: boolean, cubes: readonly State[]): Omit<Solid, "foot"> {
  switch (form) {
    case "database": return { height: 0.68, glyph: lid(0.68, 0.56), parts: [0, 1, 2].map((i) => upright(DRUM, i * 0.24, i * 0.24 + 0.2, above && i === 2 ? { ink: [0.43, 0.36].map((r): Ink => ({ points: ringAt(disc(r), 0.68), closed: true })) } : {})) };
    case "cache": return { height: 0.28, glyph: lid(0.28, 0.54), parts: [upright(DRUM, 0, 0.28, { ink: [{ points: ringAt(disc(0.41), 0.28), closed: true }] })] };
    case "queue": {
      const r = 0.29, up = 0.95;
      return { height: 2 * r, glyph: { at: [0, r * Math.cos(up), r + r * Math.sin(up)], u: [1, 0, 0], v: [0, Math.sin(up), -Math.cos(up)], size: 0.36 }, parts: [{ is: "tube", reach: 0.58, radius: r, rings: [-0.3, 0.3] }] };
    }
    case "web": {
      const b = board(0.5, 0.8, 0.14, 0, 0, lean);
      return { height: b.height, glyph: b.spot(0.33, 0.44), parts: [b.part([{ points: b.line(-0.5, 0.5, 0.65) }, ...[-0.4, -0.31, -0.22].map((x): Ink => ({ points: b.dot(x, 0.725), closed: true, look: "dot" }))])] };
    }
    case "admin": {
      const b = board(0.46, 0.54, 0.09, 0.22, 0.02, lean);
      return { height: b.height, glyph: b.spot(0.28, 0.38), parts: [upright(disc(0.3), 0, 0.05), upright(rect(0.07, 0.05, 0.02), 0.05, 0.3), b.part([])] };
    }
    case "process": {
      // An open laptop: it runs in the instance itself, in no container.
      const b = board(0.46, 0.56, 0.06, 0.05, -0.27, Math.max(0.2, lean * 0.62));
      return { height: b.height, glyph: b.spot(0.29, 0.38), parts: [b.part([]), upright(rect(0.5, 0.27, 0.06, 0, 0.15), 0, 0.07, { ink: [{ points: ringAt(rect(0.4, 0.09, 0.02, 0, 0.1), 0.07), closed: true, look: "deck" }] })] };
    }
    case "proxy": {
      const post = (x: number) => upright(rect(0.13, 0.28, 0.04, x), 0, 0.5);
      return { height: 0.7, glyph: lid(0.7, 0.48), parts: [post(-0.39), post(0.39), upright(GATE, 0.48, 0.7)] };
    }
    case "search": return { height: 0.5, glyph: lid(0.5, 0.42), parts: [upright(OCT, 0, 0.4), upright(disc(0.36), 0.4, 0.5)] };
    case "storage": return { height: 0.6, glyph: lid(0.6, 0.52), parts: [upright(disc(0.37), 0, 0.5, { top: disc(0.47) }), upright(DRUM, 0.5, 0.6)] };
    case "collector": return { height: 0.64, glyph: lid(0.64, 0.52), parts: [upright(disc(0.32), 0, 0.05), upright(disc(0.12), 0.05, 0.28), upright(disc(0.13), 0.26, 0.56, { top: disc(0.48) }), upright(DRUM, 0.56, 0.64)] };
    case "observability": {
      const [x, y, lo, hi] = [0.5, 0.42, 0.2, 0.62] as const, n = Math.hypot(hi - lo, 2 * y);
      const slope: V3 = [0, (hi - lo) / n, (2 * y) / n], at = (px: number, k: number): V3 => [px, y - 2 * y * k, lo + (hi - lo) * k];
      return {
        height: hi, glyph: { at: at(0, 0.5), u: [1, 0, 0], v: [0, slope[2], -slope[1]], size: 0.5 },
        parts: [{ is: "faces", ink: [], faces: [
          { normal: [-1, 0, 0], points: [[-x, y, 0], [-x, y, lo], [-x, -y, hi], [-x, -y, 0]] },
          { normal: [1, 0, 0], points: [[x, y, 0], [x, y, lo], [x, -y, hi], [x, -y, 0]] },
          { normal: [0, 1, 0], points: [[-x, y, 0], [x, y, 0], [x, y, lo], [-x, y, lo]] },
          { normal: slope, points: [at(-x, 0), at(x, 0), at(x, 1), at(-x, 1)] },
        ] }],
      };
    }
    case "identity": return { height: 0.46, glyph: { ...lid(0.46, 0.5), at: [0, -0.04, 0.46] }, parts: [upright(SHIELD, 0, 0.46)] };
    case "mail": return { height: 0.36, glyph: lid(0.36, 0), parts: [upright(LETTER, 0, 0.36, { ink: [{ points: [[-0.5, -0.38, 0.36], [0, 0.02, 0.36], [0.5, -0.38, 0.36]] }] })] };
    case "worker": return { height: 0.5, glyph: lid(0.5, 0.5), parts: [upright(HEX, 0, 0.5)] };
    case "job": return { height: 0.24, glyph: lid(0.24, 0.5), parts: [upright(HEX, 0, 0.24)] };
    case "group": {
      // The first cubes, those in trouble, stand at the front.
      const side = cubes.length < 2 ? 1 : cubes.length <= 4 ? 2 : 3, step = side === 3 ? 0.37 : 0.54, half = side === 3 ? 0.145 : 0.2, high = side === 3 ? 0.26 : 0.36, rows = Math.ceil(cubes.length / side);
      const at = (i: number): P => { const r = Math.floor(i / side), wide = Math.min(side, cubes.length - r * side); return { x: ((i % side) - (wide - 1) / 2) * step, y: ((rows - 1) / 2 - r) * step }; };
      return { height: high, glyph: lid(high, 0), parts: cubes.map((s, i) => ({ ...upright(rect(half, half, 0.04, at(i).x, at(i).y), 0, high), tone: TONE[s], ghost: s === "starting" })).sort((a, b) => cmp(a, b)) };
    }
    case "unknown": return { height: 0.54, glyph: lid(0.54, 0.5), parts: [upright(PLAIN, 0, 0.54)] };
    case "external": return { height: 0.4, glyph: lid(0.4, 0.5), parts: [upright(CLOUD, 0, 0.4)] };
    default: return { height: 0.58, glyph: lid(0.58), parts: [upright(BOX, 0, 0.58)] };
  }
}

/** Farther before nearer. */
const cmp = (a: Part, b: Part) => (a.is === "upright" && b.is === "upright" ? a.ring[0]!.y - b.ring[0]!.y || a.ring[0]!.x - b.ring[0]!.x : 0);

/** How many replicas something has; for a collapsed group, how many containers. */
export interface Slices { ready: number; want: number }
/** These stand in slices, one for each replica. */
const SLICED = new Set<Form>(["service", "worker", "unknown", "database", "cache", "search"]);

export function solid(form: Form, state: Sign, replicas: Slices | undefined, pitch: number, cubes: readonly State[] = ["running", "running", "running", "running"]): Solid {
  const foot = FOOT[form];
  // One that finished has nothing left to do: a quiet slab.
  if (state === "completed" && form !== "group") return { foot, height: SLAB, glyph: lid(SLAB, form === "queue" || form === "web" ? 0.42 : 0.5), parts: [upright(foot, 0, SLAB)] };
  const lean = pitch < 50 ? 0.12 : 0.12 + ((pitch - 50) / 40) * (Math.PI / 2 - 0.12);
  const s = full(form, lean, pitch > 75, cubes), tone = TONE[state];
  // One that does not run keeps its shape, as an outline.
  if (tone === "off" && form !== "group") return { ...s, foot, parts: s.parts.map((p) => ({ ...p, tone })) };
  if (replicas && replicas.want > 1 && SLICED.has(form)) {
    const n = Math.min(4, replicas.want), ready = Math.min(n, replicas.ready >= replicas.want ? n : Math.min(n - 1, replicas.ready)), height = Math.max(s.height, 0.62), gap = 0.05, each = (height - gap * (n - 1)) / n;
    return { foot, height, glyph: lid(height, 0.5), parts: Array.from({ length: n }, (_, i) => ({ ...upright(foot, i * (each + gap), i * (each + gap) + each), tone, ghost: i >= Math.max(1, ready) })) };
  }
  // Still coming up: its base is there, the rest is only drawn in outline.
  if (form === "group") return { ...s, foot };
  if (state === "starting") return { ...s, foot, parts: [upright(foot, 0, 0.06), ...s.parts.map((p) => ({ ...p, ghost: true }))] };
  return { ...s, foot, parts: tone ? s.parts.map((p) => ({ ...p, tone })) : s.parts };
}

export const solidOf = (i: { form: Form; state: Sign; slices?: Slices; cubes?: readonly State[] }, pitch: number): Solid => solid(i.form, i.state, i.slices, pitch, i.cubes);

// ---- how it looks from a camera --------------------------------------------

export interface Shade { x1: number; y1: number; x2: number; y2: number; stops: { at: number; light: number }[] }
/** One path to draw. `light` runs from 0, turned away, to 1, in full light. */
export interface Paint { d: string; as: "wall" | "top" | "face" | "ink" | "deck" | "dot"; light?: number; shade?: Shade; ghost?: boolean; tone?: Tone }

const clamp = (v: number) => Math.max(0, Math.min(1, v));

export function paint(s: Solid, view: View): Paint[] {
  const at = (p: V3) => view.at(p[0], p[1], p[2]);
  // The light stands still over the reader's left shoulder while the map turns.
  const light = (n: V3) => {
    const [right, , near] = view.turn([n[0], n[1], 0]), front = view.pitch >= 89.9 ? n[1] : near / Math.cos((view.pitch * Math.PI) / 180);
    return clamp(0.2 - 0.5 * right + 0.38 * front + 0.6 * n[2]);
  };
  const faces = (n: V3) => view.turn(n)[2] > 0.01;
  const out: Paint[] = [];
  for (const part of s.parts) {
    const ghost = part.ghost, tone = part.tone, first = out.length;
    if (part.is === "upright") {
      const top = (part.top ?? part.ring).map((p) => view.at(p.x, p.y, part.to)), low = part.ring.map((p) => view.at(p.x, p.y, part.from));
      const wall = hull([...top, ...low]);
      let x0 = Infinity, x1 = -Infinity;
      for (const p of wall) { x0 = Math.min(x0, p.x); x1 = Math.max(x1, p.x); }
      const wide = part.top && part.top.length === part.ring.length ? (part.to > part.from ? top : low) : top;
      const stops = part.ring.flatMap((p, i) => (view.turn([p.nx, p.ny, 0])[2] < -1e-6 ? [] : [{ at: clamp((wide[i]!.x - x0) / (x1 - x0 || 1)), light: light([p.nx, p.ny, 0]) }])).sort((a, b) => a.at - b.at);
      if (view.pitch < 89) out.push({ d: path(wall), as: "wall", ghost, shade: { x1: x0, y1: 0, x2: x1, y2: 0, stops: thin(stops) } });
      out.push({ d: path(top), as: "top", ghost });
    } else if (part.is === "plank") {
      const front = part.front.map(at);
      out.push({ d: path(hull([...front, ...part.back.map(at)])), as: "wall", light: 0.18, ghost }, { d: path(front), as: "face", light: light(part.normal), ghost });
    } else if (part.is === "faces") {
      for (const f of part.faces) if (faces(f.normal)) out.push({ d: path(f.points.map(at)), as: f.normal[2] > 0.5 ? "top" : "wall", light: light(f.normal), ghost });
    } else tube(part, view, light, out);
    if (!ghost) for (const i of part.ink ?? []) out.push({ d: path(i.points.map(at), i.closed), as: i.look ?? "ink" });
    if (tone) for (let i = first; i < out.length; i++) out[i]!.tone = tone;
  }
  return out;
}

/** A drum on its side, along x. */
function tube({ reach, radius: r, rings, ghost }: Part & { is: "tube" }, view: View, light: (n: V3) => number, out: Paint[]) {
  const N = 36, turn = Array.from({ length: N }, (_, i) => (i / N) * 2 * Math.PI);
  const end = (x: number): V3[] => turn.map((a) => [x, r * Math.cos(a), r + r * Math.sin(a)]);
  const at = (p: V3) => view.at(p[0], p[1], p[2]);
  const axis = view.at(1, 0), long = Math.hypot(axis.x, axis.y), px = -axis.y / long, py = axis.x / long;
  const seen = turn.map((a) => ({ a, n: [0, Math.cos(a), Math.sin(a)] as V3 })).filter((k) => view.turn(k.n)[2] > -0.05)
    .map((k) => { const p = view.at(0, r * k.n[1], r + r * k.n[2]); return { along: p.x * px + p.y * py, light: light(k.n), a: k.a }; }).sort((a, b) => a.along - b.along);
  const t0 = seen[0]!.along, t1 = seen[seen.length - 1]!.along;
  out.push({
    d: path(hull([...end(-reach).map(at), ...end(reach).map(at)])), as: "wall", ghost,
    shade: { x1: px * t0, y1: py * t0, x2: px * t1, y2: py * t1, stops: thin(seen.map((k) => ({ at: (k.along - t0) / (t1 - t0 || 1), light: k.light }))) },
  });
  if (!ghost) for (const x of rings) out.push({ d: path([...seen].map((k) => at([x, r * Math.cos(k.a), r + r * Math.sin(k.a)])), false), as: "ink" });
  for (const x of [-1, 1] as const) if (view.turn([x, 0, 0])[2] > 0.01) out.push({ d: path(end(x * reach).map(at)), as: "face", light: light([x, 0, 0]), ghost });
}

/** Only the stops that change the picture. */
function thin(stops: Shade["stops"]): Shade["stops"] {
  return stops.filter((s, i) => {
    const a = stops[i - 1], b = stops[i + 1];
    if (!a || !b) return true;
    const k = (s.at - a.at) / (b.at - a.at || 1);
    return Math.abs(a.light + (b.light - a.light) * k - s.light) > 0.015 || s.at - a.at > 0.2;
  });
}

export const footprint = (ring: readonly Rim[], view: View, by = 0): string => path((by ? grow(ring, by) : ring).map((p) => view.at(p.x, p.y)));

/** The ground a solid darkens, away from the light. */
export const shadow = (s: Solid, view: View): string => {
  if (!s.height) return "";
  const at = view.at(0, 0), to = view.ground(at.x + 34 * s.height, at.y - 6 * s.height);
  const ring = s.foot.map((p) => view.at(p.x, p.y)), far = s.foot.map((p) => view.at(p.x + to.x, p.y + to.y));
  return path(hull([...ring, ...far]));
};
