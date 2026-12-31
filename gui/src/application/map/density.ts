// How much a map shows at once. The numbers come from looking at samples of 12
// to 60 containers in the panel's usual sizes.
import { isFailing } from "../shared/words";
import { fitWorld } from "./boxes";
import { FAR, HOME, viewOf } from "./camera";
import { tidy } from "./layout";
import type { Line, Scene } from "./prepare";
import { layout, type Places, type World } from "./world";

export { NARROW } from "../width";
import { NARROW } from "../width";

/** Units of line on a unit of ground above which a map is quiet: a line then
 * shows when one points at a block it belongs to. Twenty-six lines between
 * twenty-four containers in five groups are at 1.1 and clear; nine services
 * that share three stores are at 2.2, sixty in one namespace at 1.8 to 2.4. */
const CROWDED = 1.6;
export function isBusy(scene: Scene, world: World, plumbing: boolean): boolean {
  const lines = scene.lines.filter((l) => plumbing || !l.plumbing);
  let long = 0;
  for (const l of lines) { const a = world.at.get(l.from), b = world.at.get(l.to); if (a && b) long += Math.abs(a.x - b.x) + Math.abs(a.y - b.y); }
  return lines.length > 20 && long > CROWDED * world.plates.reduce((s, p) => s + p.w * p.h, 0);
}

/** Above this many lines, always draw just the immediate neighbourhood. */
export const MOST_LINES = 200;

/** Keep failures visible even when a busy map hides other connections. */
export function shownLines(lines: readonly Line[], quiet: boolean, pointed: { item?: string; line?: string }, lit?: ReadonlySet<string>): readonly Line[] {
  if (!quiet) return lines;
  return lines.filter((l) => (lines.length <= MOST_LINES && isFailing(l)) || lit?.has(l.id) || l.from === pointed.item || l.to === pointed.item || l.id === pointed.line);
}

/** Up to this many containers there is room to say how each of them does. */
export const FEW = 3;

/** The groups to open a map with collapsed: none, unless the panel is too small
 * for the names of what is in them. Groups in trouble stay open, except in a sidebar. */
export function firstLayout(scene: Scene, width: number, height: number): { closed: Set<string>; places?: Places } {
  if (scene.groups.length < 2 || !scene.items.length) return { closed: new Set() };
  if (width < NARROW) return { closed: new Set(scene.groups.map((g) => g.id)) };
  // Keep this work. Trying alternative layouts with all their lines is the
  // most expensive part of a first look at a large application.
  const places = tidy(scene, width / height);
  const zoom = fitWorld(layout(scene, places), viewOf(HOME), width, height)?.zoom ?? 1;
  if (zoom >= FAR.names) return { closed: new Set(), places };
  const closed = new Set(scene.groups.filter((g) => scene.items.every((i) => i.group !== g.id || !i.trouble)).map((g) => g.id));
  return { closed, places: closed.size ? undefined : places };
}
