// The requests on their way: small elements the compositor moves, made for
// traced lines only. They live across snapshots: a line that is still the same
// keeps its dots where they are.
import type { P, View } from "./geometry";
import type { Line } from "./prepare";
import { lengthOf, pieces, type Route } from "./routing";

/** Units of the ground a dot covers in a second, and how many there may be. */
const SPEED = 1.25, MOST = 4, ALL = 64;

/** How many dots stand for a rate on a line this long. A line that has some
 * keeps their number while the rate only wavers. */
export function dotsFor(rps: number, length: number, now = 0): number {
  if (!(rps > 0)) return 0;
  const want = (length / 3.2) * (0.35 + Math.log10(1 + rps) * 0.45);
  return now && Math.abs(want - now) < 0.85 ? now : Math.max(1, Math.min(MOST, Math.round(want)));
}

interface Dot { el: HTMLElement; run: Animation }
interface Way { points: readonly P[]; view: string; frames: Keyframe[]; time: number; dots: Dot[] }

export class Flow {
  private readonly ways = new Map<string, Way>();
  private readonly phases = new Map<string, number>();
  private paused = false;
  constructor(private readonly host: HTMLElement) {}

  /** Makes the dots match the lines; what did not change goes on undisturbed. */
  sync(lines: readonly Line[], routes: ReadonlyMap<string, Route>, view: View, shown: (l: Line) => boolean, fails: (l: Line) => boolean): void {
    const at = `${view.yaw} ${view.pitch}`, seen = new Set<string>();
    let left = ALL;
    // The busiest first. At the limit let a dot keep its place through
    // small fluctuations, up to a tenth of the measured rate.
    const priority = (l: Line) => (l.rps ?? 0) * (this.ways.has(l.id) || this.phases.has(l.id) ? 1.1 : 1);
    for (const l of [...lines].sort((a, b) => priority(b) - priority(a))) {
      if (!left) break;
      const r = routes.get(l.id);
      if (!r || l.source !== "traces" || l.rps === undefined || l.rps <= 0 || !shown(l)) continue;
      let way = this.ways.get(l.id), phase = this.phases.get(l.id) ?? hash(l.id);
      if (way && (way.points !== r.points || way.view !== at)) {
        // Where the first dot was, so that a new angle does not start it over.
        phase = progress(way.dots[0]) ?? phase;
        this.drop(way);
        way = undefined;
      }
      if (!way) {
        const line = pieces(r.points), all = lengthOf(line);
        if (!all) continue;
        let sum = 0;
        const frames = line.map((p, i) => {
          if (i) sum += Math.hypot(p.x - line[i - 1]!.x, p.y - line[i - 1]!.y);
          const s = view.at(p.x, p.y);
          return { offset: Math.min(1, sum / all), transform: `translate(${s.x.toFixed(1)}px, ${s.y.toFixed(1)}px)` };
        });
        way = { points: r.points, view: at, frames, time: (all / SPEED) * 1000, dots: [] };
        this.ways.set(l.id, way);
      }
      const many = Math.min(left, dotsFor(l.rps, (way.time / 1000) * SPEED, way.dots.length)), fresh = !way.dots.length;
      seen.add(l.id);
      left -= many;
      while (way.dots.length > many) this.remove(way.dots.pop()!);
      while (way.dots.length < many) way.dots.push(this.make(way, fresh ? phase + way.dots.length / many : gap(way.dots)));
      const bad = fails(l);
      // Failing calls are square, and every other one of a failing line's.
      way.dots.forEach((d, i) => { const look = bad && i % 2 === 0 ? "is-failing" : ""; if (d.el.className !== look) d.el.className = look; });
    }
    this.phases.clear();
    for (const [id, way] of this.ways) if (!seen.has(id)) { this.drop(way); this.ways.delete(id); }
  }
  private make(way: Way, phase: number): Dot {
    const el = this.host.appendChild(this.host.ownerDocument.createElement("i")), run = el.animate(way.frames, { duration: way.time, iterations: Infinity });
    run.currentTime = way.time * (phase % 1);
    if (this.paused) run.pause();
    return { el, run };
  }
  private remove(d: Dot) { d.run.cancel(); d.el.remove(); }
  private drop(way: Way) { for (const d of way.dots) this.remove(d); }
  pause(on: boolean): void {
    if (on === this.paused) return;
    this.paused = on;
    for (const w of this.ways.values()) for (const d of w.dots) if (on) d.run.pause(); else d.run.play();
  }
  /** During a turn there are no dots to project each frame. Keep each
   * line's progress for when its new path becomes visible. */
  hide(): void {
    for (const [id, way] of this.ways) {
      this.phases.set(id, progress(way.dots[0]) ?? hash(id));
      this.drop(way);
    }
    this.ways.clear();
  }
  clear(): void {
    this.phases.clear();
    for (const w of this.ways.values()) this.drop(w);
    this.ways.clear();
  }
}
const progress = (d: Dot | undefined): number | undefined => (d ? Number(d.run.effect?.getComputedTiming().progress) || 0 : undefined);
/** The middle of the longest stretch of a line without a dot. */
function gap(dots: readonly Dot[]): number {
  const at = dots.map((d) => progress(d) ?? 0).sort((a, b) => a - b);
  let best = 0, most = -1;
  at.forEach((p, i) => { const long = (at[i + 1] ?? at[0]! + 1) - p; if (long > most) [best, most] = [p + long / 2, long]; });
  return best;
}
const hash = (s: string) => { let h = 7; for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0; return (h % 997) / 997; };
