// The solids. One drawing is made for each different form and state, and every
// block that looks so uses it: sixty blocks are some ten drawings.
import { memo, useMemo, type MouseEvent } from "react";
import type { View } from "./geometry";
import type { Lit } from "./Ground";
import type { World } from "./world";
import { Glyph } from "../shared/marks";
import type { Item } from "./prepare";
import { FOOT, footprint, paint, solidOf, type Paint, type Solid } from "./shapes";
import { cx } from "../shared/kit";

const look = (i: Item) => `${i.form}-${i.form === "group" ? (i.cubes ?? []).map((s) => s.slice(0, 3)).join("") : i.state}${i.slices && i.slices.want > 1 && !i.cubes ? `-${i.slices.ready}-${i.slices.want}` : ""}`;

export function Drawing({ id, solid: s, view, state }: { id: string; solid: Solid; view: View; state: string }) {
  const paints = paint(s, view);
  return (
    <g id={id} className={`av-solid is-${state}`}>
      {paints.map((p, i) => p.shade && p.tone !== "off" && (
        <linearGradient key={i} id={`${id}-${i}`} gradientUnits="userSpaceOnUse" x1={p.shade.x1.toFixed(1)} y1={p.shade.y1.toFixed(1)} x2={p.shade.x2.toFixed(1)} y2={p.shade.y2.toFixed(1)}>
          {p.shade.stops.map((q, k) => <stop key={k} offset={q.at.toFixed(3)} style={{ stopColor: wall(p, q.light) }} />)}
        </linearGradient>
      ))}
      {paints.map((p, i) => <path key={i} d={p.d} className={cx(`av-${p.as}`, p.ghost && "is-ghost", p.tone && `is-${p.tone}`)} style={fill(p, `${id}-${i}`)} />)}
    </g>
  );
}
const wall = (p: Paint, light: number) => { const tone = p.tone === "danger" || p.tone === "warning" ? `-${p.tone}` : ""; return `color-mix(in oklab, var(--av-wall-lit${tone}) ${Math.round(light * 100)}%, var(--av-wall${tone}))`; };
const fill = (p: Paint, id: string) => (p.tone === "off" ? undefined : p.shade ? { fill: `url(#${id})` } : p.as === "wall" ? { fill: wall(p, p.light ?? 0.3) } : undefined);

export const Blocks = memo(function Blocks({ world, view, prefix, selected, lit, onPoint, onPick }: { world: World; view: View; prefix: string; selected?: string; lit?: Lit; onPoint: (id: string | undefined) => void; onPick: (i: Item, e: MouseEvent) => void }) {
  // Counter samples change the nodes but leave their SVG drawings alone.
  const shapes = [...new Set(world.nodes.map(({ item }) => look(item)))].join(" ");
  const looks = useMemo(() => {
    const out = new Map<string, { solid: Solid; state: string }>();
    for (const { item } of world.nodes) if (!out.has(look(item))) out.set(look(item), { solid: solidOf(item, view.pitch), state: item.form === "external" ? "outside" : item.state });
    return out;
  }, [shapes, view]);
  const drawings = useMemo(() => [...looks].map(([k, s]) => <Drawing key={k} id={`${prefix}-${k}`} solid={s.solid} state={s.state} view={view} />), [looks, view, prefix]);
  // Nearer over farther.
  const order = useMemo(() => [...world.nodes].sort((a, b) => view.near(a.x, a.y) - view.near(b.x, b.y)), [world, view]);
  return (
    <>
      <defs>{drawings}</defs>
      {order.map(({ item, x, y }) => {
        const at = view.at(x, y), s = looks.get(look(item))!.solid, g = s.glyph;
        return (
          <g key={item.id} data-block={item.id} style={{ transform: `translate(${at.x}px, ${at.y}px)` }}
            className={cx("av-block", `is-${item.form === "external" ? "outside" : item.state}`, selected === item.id && "is-selected", lit && !lit.soft && !lit.items.has(item.id) && "is-faded")}
            onPointerEnter={() => onPoint(item.id)} onPointerLeave={() => onPoint(undefined)} onClick={(e) => onPick(item, e)}>
            {/* The ring of what is selected goes around the one that says what is wrong. */}
            <path className="av-foot" d={footprint(FOOT[item.form], view, item.form === "group" ? 0.14 : 0.17)} />
            {selected === item.id && <path className="av-chosen" d={footprint(FOOT[item.form], view, 0.29)} />}
            <use href={`#${prefix}-${look(item)}`} />
            {g.size > 0 && <g transform={view.plane(g.at, g.u, g.v, (g.size * 64) / 24)} className="av-glyph"><Glyph node={item.node} look={item.form} name={item.name} /></g>}
          </g>
        );
      })}
    </>
  );
});
