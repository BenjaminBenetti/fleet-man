// The words on the map. They stand upright in every view, keep a readable size
// at every zoom, and lie over the blocks, so nothing can hide them.
import { ChevronDown } from "lucide-react";
import { memo, useMemo, type MouseEvent } from "react";
import type { AppGroup } from "../model";
import { ASIDE, ASIDE_UP, flagCorner, hasFlag, labelTop, noteAt, titleBox } from "./boxes";
import { zoomOf } from "./camera";
import type { Chip, Wish } from "./chips";
import type { View } from "./geometry";
import type { Lit } from "./Ground";
import type { World } from "./world";
import { GroupIcon, Mark } from "../shared/marks";
import type { Item, Line, Scene } from "./prepare";
import { breakdown, count, isFailing, ms, noteOf, rate, share } from "../shared/words";
import { cpuOf, cx, memoryOf } from "../shared/kit";

const move = (x: number, y: number) => ({ transform: `translate(${x.toFixed(1)}px, ${y.toFixed(1)}px)` });

export const Labels = memo(function Labels({ world, view, step, few, selected, current, lit, near, describe, onPoint, onPick, onFocus }: {
  world: World; view: View; /** The zoom, in steps. */ step: number; /** There is room to say how each does. */ few: boolean; selected?: string; /** The one Tab stops at. */ current?: string; lit?: Lit; /** Named even from far away. */ near?: ReadonlySet<string>;
  describe: (i: Item) => string; onPoint: (id: string | undefined) => void; onPick: (i: Item, e: MouseEvent) => void; onFocus: (id: string) => void;
}) {
  const below = labelTop(view), zoom = zoomOf(step);
  return world.nodes.map(({ item, x, y }) => {
    const p = view.at(x, y), corner = flagCorner(item, view), outside = item.form === "external", fell = lit?.way?.item === item.id, note = noteAt(item, zoom), all = item.members ? note : item.node && whole(item);
    // What works has no mark: on a map one looks for what does not.
    const sign = !outside && item.state !== "running", flag = hasFlag(item, fell);
    return (
      <div key={item.id} data-label={item.id} style={move(p.x, p.y)}
        className={cx("av-tag", `is-${item.trouble === "called" || item.trouble === "ended" ? "off-bad" : item.state}`, item.trouble && "is-bad", outside && "is-outside", world.beside && "is-beside", selected === item.id && "is-selected", (lit?.items.has(item.id) || near?.has(item.id)) && "is-near", near?.has(item.id) && "is-pointed", lit && !lit.soft && !lit.items.has(item.id) && "is-faded")}>
        {flag && <span className={cx("av-flag", item.trouble && "is-bad")} style={{ left: corner.x, top: corner.y }}><Mark state={fell ? "failing" : item.state} /></span>}
        <div className="av-label" style={world.beside ? { left: ASIDE, top: -ASIDE_UP } : { top: below }} onPointerEnter={() => onPoint(item.id)} onPointerLeave={() => onPoint(undefined)} onClick={(e) => onPick(item, e)}>
          <button type="button" className="av-name" tabIndex={item.id === current ? 0 : -1} aria-label={describe(item)} aria-pressed={selected === item.id} onFocus={() => onFocus(item.id)}>
            {sign && !flag && <Mark state={item.state} />}
            <span>{item.name}</span>
          </button>
          {note && <span className="av-note is-short">{note}</span>}
          {all && <span className="av-note is-whole">{all}</span>}
        </div>
        {few && item.node && <Facts item={item} at={world.nodes.length > 1 ? corner.x + 22 : edge(world, item.group, view) - p.x + 16} />}
      </div>
    );
  });
});
/** What a closer look says: the whole reason. */
const whole = (i: Item): string => { const n = noteOf(i.node!, i.trouble); return n.full ?? n.text; };

/** A map with room to spare says how each of its containers does. */
function Facts({ item: i, at }: { item: Item; at: number }) {
  const n = i.node!, up = i.state === "running", all: [string, string][] = [];
  if (n.ports?.length) all.push([n.ports.length > 1 ? "Ports" : "Port", n.ports.slice(0, 3).join(", ")]);
  if (up && n.cpu !== undefined) all.push(["CPU", cpuOf(n.cpu)]);
  if (up && n.memory) all.push(["Memory", memoryOf(n.memory)]);
  if (n.restarts) all.push(["Restarts", String(n.restarts)]);
  if (!all.length) return null;
  return <dl className="av-facts" style={{ left: at }}>{all.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>;
}

/** Where a platform ends on the right: beside a lone container is free ground. */
function edge(world: World, group: string, view: View): number {
  const p = world.plates.find((q) => q.id === group);
  return p ? Math.max(view.at(p.x + p.w, p.y).x, view.at(p.x + p.w, p.y + p.h * 0.6).x) : 0;
}

export const Titles = memo(function Titles({ world, scene, view, step, onCollapse }: { world: World; scene: Scene; view: View; step: number; onCollapse: (group: string) => void }) {
  const groups = useMemo(() => new Map(scene.groups.map((g) => [g.id, g])), [scene]), zoom = zoomOf(step);
  return world.plates.map((p) => {
    const g = groups.get(p.id)!, box = titleBox(p, world.nodes, view, zoom);
    // A collapsed group is named by its block.
    if (!box || !p.title) return null;
    const nodes = scene.items.flatMap((i) => (i.group === p.id && i.node ? [i.node] : []));
    return (
      <div key={p.id} className="av-tag" style={move(box.x, box.y + box.height)}>
        <button type="button" className="av-title" style={{ maxWidth: box.width + 14 / zoom }} aria-expanded tabIndex={-1} aria-label={`${g.name}: ${breakdown(nodes).join(", ")}. Collapse the group`} title={titleTip(g, breakdown(nodes))} onClick={() => onCollapse(p.id)}>
          <GroupIcon kind={g.kind} /><b>{g.name}</b>
          {p.title.counts.slice(0, box.counts).map((c) => <span key={c.state} className={cx("av-title-count", `is-${c.state}`)}><Mark state={c.state} />{c.many}</span>)}
          <ChevronDown className="av-chevron" aria-hidden />
        </button>
      </div>
    );
  });
});
const SORTS: Record<AppGroup["kind"], string> = { compose: "Compose project", kubernetes: "Namespace", containers: "Containers of no project", instance: "Runs in the instance itself" };
const titleTip = (g: AppGroup, states: string[]) => [`${SORTS[g.kind] ?? "Group"} ${g.name}${g.where ? ` (${g.where})` : ""}`, ...states, "Click to collapse"].join("\n");

/** What is known of a line, in words. */
export function lineNote(l: Line): string {
  if (l.source === "declared") return l.edges.length > 1 ? count(l.edges.length, "Compose dependency", "Compose dependencies") : "Compose dependency";
  const many = l.edges.length > 1 ? `${count(l.edges.length, "connection")} · ` : "";
  if (l.source === "sockets") return l.past ? `${many}was connected` : `${many}open connection, call rate unknown`;
  return many + [l.rps === undefined ? "call rate unknown" : rate(l.rps), isFailing(l) ? `${share(l.errors!)} fail` : "", l.p95 === undefined ? "" : `p95 ${ms(l.p95)}`].filter(Boolean).join(" · ");
}

export function failureChip(id: string, errors: number): Wish {
  // Use the line ID to break ties, not a fluctuating percentage. Leave
  // room for a decimal or a third digit without moving the other labels.
  return { id, text: `${share(errors)} fail`, weight: 10, minChars: 9 };
}

export const Chips = memo(function Chips({ chips, bad }: { chips: readonly Chip[]; bad: (id: string) => boolean }) {
  return chips.map((c) => <div key={c.id} className={cx("av-tag", c.must && "is-front")} style={move(c.x, c.y)}><span className={cx("av-chip", bad(c.id) && "is-failing")} data-chip={c.id}>{c.text}</span></div>);
});
