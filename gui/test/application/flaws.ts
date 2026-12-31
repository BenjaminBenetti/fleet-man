// What is wrong with a picture, measured: labels that other blocks or lines
// run over, and lines that a block hides so that it looks like a hop.
import { around, HALF, hull, inside, type Box, type P, type View } from "../../src/application/map/geometry";
import { type } from "../../src/application/map/camera";
import type { World } from "../../src/application/map/world";
import { labelTop } from "../../src/application/map/boxes";
import { LABEL, pieces, type Route } from "../../src/application/map/routing";
import { solid } from "../../src/application/map/shapes";

const hits = (a: Box, b: Box) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
export interface Flaws { covered: string[]; crossed: string[]; hidden: string[]; overlap: string[] }

export function flaws(world: World, routes: readonly Route[], view: View, zoom = 1): Flaws {
  const labels = world.nodes.map((n) => {
    const p = view.at(n.x, n.y), half = LABEL.half(n.item.name, zoom, world.col);
    return { id: n.item.id, near: view.near(n.x, n.y), box: { x: p.x - half, y: p.y + labelTop(view), width: 2 * half, height: type(zoom).name * 1.15 } };
  });
  const bodies = world.nodes.map((n) => {
    const s = solid(n.item.form, n.item.state, undefined, view.pitch), foot = s.foot.map((p) => ({ x: n.x + p.x, y: n.y + p.y }));
    return { id: n.item.id, n, shape: hull(foot.flatMap((p) => [view.at(p.x, p.y), view.at(p.x, p.y, s.height)])) };
  });
  const covered = labels.filter((l) => bodies.some((b) => b.id !== l.id && hits(l.box, around(b.shape)) && samples(l.box).some((p) => inside(b.shape, p.x, p.y)))).map((l) => l.id);
  const overlap = labels.filter((l, i) => labels.some((o, j) => j !== i && hits(l.box, o.box))).map((l) => l.id);
  const crossed = new Set<string>(), hidden = new Set<string>();
  for (const r of routes) {
    const line = pieces(r.points);
    for (let i = 1; i < line.length; i++) {
      const a = line[i - 1]!, b = line[i]!, n = Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / 0.05);
      for (let k = 0; k <= n; k++) {
        const x = a.x + ((b.x - a.x) * k) / n, y = a.y + ((b.y - a.y) * k) / n, p = view.at(x, y);
        for (const l of labels) if (p.x > l.box.x && p.x < l.box.x + l.box.width && p.y > l.box.y && p.y < l.box.y + l.box.height) crossed.add(l.id);
        for (const o of bodies) if (o.id !== r.from && o.id !== r.to && inside(o.shape, p.x, p.y) && !(Math.abs(x - o.n.x) < HALF && Math.abs(y - o.n.y) < HALF)) hidden.add(`${r.id.replace("\n", ">")} behind ${o.id}`);
      }
    }
  }
  return { covered, crossed: [...crossed], hidden: [...hidden], overlap };
}
const samples = (b: Box): P[] => [0, 1, 2, 3, 4, 5, 6].flatMap((i) => [2, b.height / 2, b.height - 2].map((y) => ({ x: b.x + (b.width * i) / 6, y: b.y + y })));
