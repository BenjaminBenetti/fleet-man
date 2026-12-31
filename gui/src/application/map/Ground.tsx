// What lies on the ground: platforms, shadows, the rings that say something is
// wrong, and the lines.
import { memo, useMemo, type MouseEvent } from "react";
import { hull, path, rect, UNIT, type P, type View } from "./geometry";
import type { World } from "./world";
import type { Line, Scene } from "./prepare";
import { isFailing } from "../shared/words";
import { crossings, hitOrder, trace, type Route } from "./routing";
import { FOOT, footprint, shadow, solidOf } from "./shapes";
import { cx } from "../shared/kit";

/** What stands out while something is selected or pointed at. */
export interface Lit {
  items: ReadonlySet<string>;
  lines: ReadonlySet<string>;
  /** Others step back only a little: it is a passing look. */
  soft?: boolean;
  /** One request's way: what to write on its lines, and the line or the item it failed at. */
  way?: { notes: ReadonlyMap<string, string>; line?: string; item?: string };
}
/** Whether a line is drawn as failing. On the way of one request only the line where that one failed is. */
export const fails = (l: Line, lit?: Lit): boolean => (lit?.way && lit.lines.has(l.id) ? lit.way.line === l.id : isFailing(l));

const DEPTH = 0.13;
export const Plates = memo(function Plates({ world, scene, view }: { world: World; scene: Scene; view: View }) {
  const kinds = useMemo(() => new Map(scene.groups.map((g) => [g.id, g.kind])), [scene]);
  return [...world.plates].sort((a, b) => view.near(a.x, a.y) - view.near(b.x, b.y)).map((p) => {
    const ring = rect(p.w / 2, p.h / 2, 0.32, p.w / 2, p.h / 2, 14), at = view.at(p.x, p.y);
    const top = ring.map((q) => view.at(q.x, q.y)), low = ring.map((q) => view.at(q.x, q.y, -DEPTH));
    return (
      <g key={p.id} className={cx("av-plate", `is-${kinds.get(p.id)}`)} style={{ transform: `translate(${at.x}px, ${at.y}px)` }}>
        <path className="av-plate-side" d={path(hull([...top, ...low]))} />
        <path className="av-plate-top" d={path(top)} />
      </g>
    );
  });
});

export const Shadows = memo(function Shadows({ world, view, lit }: { world: World; view: View; lit?: Lit }) {
  return world.nodes.map(({ item, x, y }) => {
    const at = view.at(x, y), s = solidOf(item, view.pitch), off = item.state === "stopped" || item.state === "absent", ring = item.form === "group" ? undefined : item.trouble ? (item.trouble === "failing" ? "failing" : item.trouble === "unhealthy" ? "unhealthy" : "stopped") : item.state === "unknown" ? "unknown" : undefined;
    return (
      <g key={item.id} style={{ transform: `translate(${at.x}px, ${at.y}px)` }} className={cx("av-base", lit && !lit.soft && !lit.items.has(item.id) && "is-faded")}>
        {item.form !== "external" && !off && <path className="av-shade" d={shadow(s, view)} />}
        {ring && <path className={cx("av-ring", `is-${ring}`)} d={footprint(FOOT[item.form], view, 0.17)} />}
      </g>
    );
  });
});

export function lineWidth(l: Line): number {
  if (l.source !== "traces") return 1.5;
  // A failing line has its colour; it need not be the thickest as well.
  return (1.6 + Math.min(2.4, Math.log10(1 + (l.rps ?? 0)) * 1.05)) * (isFailing(l) ? 0.75 : 1);
}

/** From far away lines keep a width one can see. */
const thick = (w: number) => ({ strokeWidth: `calc(${w.toFixed(2)}px * var(--av-thick, 1))` });
/** How far an edge reaches to both sides of a crossing, in units. */
const BED = 0.17;

export const Lines = memo(function Lines({ world, lines, routes, view, lit, onPoint, onPick }: { world: World; lines: readonly Line[]; routes: ReadonlyMap<string, Route>; view: View; lit?: Lit; onPoint: (id: string | undefined) => void; onPick: (l: Line, e: MouseEvent) => void }) {
  // Lines that join up are drawn together, the stronger over the weaker.
  const sorted = useMemo(() => {
    const by = new Map<string, Line[]>(), weight = (l: Line) => (l.source === "declared" ? 0 : l.source === "sockets" ? 1 : isFailing(l) ? 3 : 2);
    for (const l of lines) if (routes.has(l.id)) { const k = `${l.to}\n${isFailing(l)}`; by.set(k, [...(by.get(k) ?? []), l]); }
    return [...by].map(([key, g]) => ({ key, lines: g.sort((a, b) => weight(a) - weight(b)) })).sort((a, b) => weight(a.lines[a.lines.length - 1]!) - weight(b.lines[b.lines.length - 1]!));
  }, [lines, routes]);
  const order = lit ? [...sorted].sort((a, b) => Number(a.lines.some((l) => lit.lines.has(l.id))) - Number(b.lines.some((l) => lit.lines.has(l.id)))) : sorted;
  const beds = useMemo(() => {
    const at = new Map(sorted.flatMap((g) => g.lines).map((l, i) => [l.id, i])), out = new Map<string, { d: string; street: boolean }[]>();
    for (const { route, at: p, along } of crossings([...routes.values()].filter((r) => at.has(r.id)), (a, b) => at.get(a.id)! > at.get(b.id)!)) {
      const [dx, dy] = along ? [0, BED] : [BED, 0], street = !world.plates.some((q) => p.x > q.x && p.x < q.x + q.w && p.y > q.y && p.y < q.y + q.h);
      out.set(route.id, [...(out.get(route.id) ?? []), { street, d: path([view.at(p.x - dx, p.y - dy), view.at(p.x + dx, p.y + dy)], false) }]);
    }
    return out;
  }, [sorted, routes, world, view]);
  // Hover changes the paint order. It must not change what a click will pick.
  const targets = useMemo(() => hitOrder(sorted.flatMap((g) => g.lines), routes), [sorted, routes]);
  const paths = useMemo(() => new Map(targets.map((l) => [l.id, trace(routes.get(l.id)!.points, view)])), [targets, routes, view]);
  const ink = order.map(({ key, lines: group }) => (
    <g key={key}>
      {group.map((l) => (!lit || lit.lines.has(l.id)) && beds.get(l.id)?.map((b, i) => <path key={`${l.id} ${i}`} className={cx("av-bed", b.street && "is-street")} d={b.d} style={thick(lineWidth(l) + 5)} />))}
      {(lit ? [...group].sort((a, b) => Number(lit.lines.has(a.id)) - Number(lit.lines.has(b.id))) : group).map((l) => {
        const r = routes.get(l.id)!, hot = lit?.lines.has(l.id);
        return (
          <g key={`${l.id}:${r.rev}`} className={cx("av-line", `is-${l.source}`, fails(l, lit) && "is-failing", l.plumbing && "is-plumbing", l.past && "is-past", hot && "is-hot", lit && !hot && (lit.soft ? "is-quiet" : "is-faded"))}>
            <path className="av-wire" d={paths.get(l.id)} style={thick(lineWidth(l))} />
            <Head points={r.points} view={view} line={l} />
          </g>
        );
      })}
    </g>
  ));
  return <>{ink}{targets.map((l) => (
    <path key={l.id} className="av-hit" d={paths.get(l.id)} data-line={l.id}
      onPointerEnter={() => onPoint(l.id)} onPointerLeave={() => onPoint(undefined)} onClick={(e) => onPick(l, e)} />
  ))}</>;
});

/** Traffic has a full arrowhead; a connection that is only open, or only
 * declared, has an open one: it says who calls, not that calls are made. */
function Head({ points, view, line }: { points: readonly P[]; view: View; line: Line }) {
  const a = points[points.length - 2]!, b = points[points.length - 1]!, n = Math.hypot(b.x - a.x, b.y - a.y) || 1, dx = (b.x - a.x) / n, dy = (b.y - a.y) / n;
  const long = line.source === "traces" ? 0.27 : 0.2, wide = line.source === "traces" ? 0.12 + lineWidth(line) / UNIT / 1.6 : 0.13;
  const at = (back: number, side: number) => view.at(b.x - dx * back - dy * side, b.y - dy * back + dx * side);
  return line.source === "traces" ? <path className="av-head" d={path([at(0, 0), at(long, wide), at(long, -wide)])} /> : <path className="av-head is-open" d={path([at(long, wide), at(0.015, 0), at(long, -wide)], false)} />;
}
