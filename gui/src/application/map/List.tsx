// The same application as a list: for a sidebar, for finding something by name,
// and for a screen reader. What wants a look comes first.
import { Unplug } from "lucide-react";
import { useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { cpuOf, cx, memoryOf } from "../shared/kit";
import { demand } from "../shared/demand";
import type { AppEdge, AppNode } from "../model";
import { GroupIcon, Mark, NodeIcon } from "../shared/marks";
import { OUTSIDE, type Item, type Scene } from "./prepare";
import { count, gist, isFailing, isOff, primaryPort, rate, sentence, share, STATE, stateOf, whatIs } from "../shared/words";

const WORST = ["failing", "unhealthy", "called", "ended"];

// Keep the extra "Needs attention" rows distinct even if a real ID starts
// with the marker. The same key is used when the details return focus.
export const rowId = (id: string, trouble = false) =>
  (trouble ? "!" : "") + id.replace(/^!+/, (prefix) => prefix + prefix);

const QUIET = "No telemetry seen from it, while others send theirs";

export function List({ scene, found, selected, describe, onPick }: { scene: Scene; found?: readonly AppNode[]; selected?: string; describe: (n: AppNode) => string; onPick: (n: AppNode) => void }) {
  const at = useRef<HTMLDivElement>(null), [current, setCurrent] = useState<string>();
  const groups = useMemo(() => {
    // A search narrows the rows, never the set of callers used for the totals.
    const ids = found && new Set(found.map((n) => n.id));
    const rows = ids ? scene.items.filter((i) => ids.has(i.id)) : scene.items;
    const own = scene.groups.map((g) => ({ key: g.id, g: g as typeof g | undefined, name: g.name, items: rows.filter((i) => i.group === g.id && i.node) })), outside = rows.filter((i) => i.group === OUTSIDE);
    return [...own, { key: OUTSIDE, g: undefined, name: "Outside this instance", items: outside }].filter((x) => x.items.length);
  }, [scene, found]);
  const wrong = useMemo(() => (found ? [] : scene.items.filter((i) => i.trouble).sort((a, b) => WORST.indexOf(a.trouble!) - WORST.indexOf(b.trouble!))), [scene, found]);
  const traffic = useMemo(() => {
    const by = new Map<string, AppEdge[]>();
    for (const line of scene.lines) {
      if (line.source !== "traces" || line.plumbing) continue;
      const edges = by.get(line.to);
      if (edges) edges.push(...line.edges);
      else by.set(line.to, [...line.edges]);
    }
    return new Map([...by].map(([to, edges]) => [to, demand(edges)]));
  }, [scene]);
  const heard = scene.items.some((i) => i.node?.telemetry);
  // One in trouble is in the list twice: at the top, and in its group.
  const rows = [...wrong.map((i) => rowId(i.id, true)), ...groups.flatMap((x) => x.items.map((i) => rowId(i.id)))];
  const chosen = selected === undefined ? undefined : rowId(selected);
  const stop = current && rows.includes(current) ? current : chosen !== undefined && rows.includes(chosen) ? chosen : rows[0];
  const keys = (e: KeyboardEvent) => {
    if (!rows.length || e.ctrlKey || e.metaKey || e.altKey) return;
    const i = rows.indexOf(stop ?? ""), to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: rows.length - 1 }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    const next = rows[Math.max(0, Math.min(rows.length - 1, to))]!;
    setCurrent(next);
    at.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(next)}"]`)?.focus();
  };
  const row = (item: Item, key = rowId(item.id), group?: string) => {
    const n = item.node!, s = stateOf(n), outside = n.kind === "external", port = primaryPort(n);
    const why = [n.reason && s !== "running" && sentence(n.reason), item.trouble === "called" && "Something still calls it"].filter(Boolean).join(". ");
    const mute = heard && !n.telemetry && !n.product && s === "running" && ["service", "worker", "web"].includes(n.kind);
    const t = traffic.get(n.id), calls = t?.rps === undefined ? "" : t.rps ? rate(t.rps) : "no calls";
    const failed = t?.errors !== undefined && isFailing({ source: "traces", errors: t.errors }) ? `${share(t.errors)} fail` : "";
    const numbers = [calls, failed].filter(Boolean).join(", ");
    return (
      <button key={key} type="button" role="option" data-row={key} aria-selected={selected === n.id} aria-label={[describe(n), mute && QUIET, numbers && `Incoming calls: ${numbers}`].filter(Boolean).join(". ")} tabIndex={key === stop ? 0 : -1}
        className={cx("av-row", `is-${s}`, selected === n.id && "is-selected")} onFocus={() => setCurrent(key)} onClick={() => onPick(n)}>
        <span className="av-tile"><NodeIcon n={n} size={16} /></span>
        <span className="av-row-name"><b title={n.name}>{n.name}</b>{mute && <span className="av-row-mute" data-tip={QUIET}><Unplug size={12} aria-hidden /></span>}</span>
        <span className="av-row-what">{whatIs(n)}{group ? ` in ${group}` : port ? ` · :${port}` : ""}</span>
        <span className="av-row-state">{outside ? <span className="muted">Outside</span> : <><Mark state={s} />{STATE[s].word}</>}</span>
        {why && <span className={cx("av-row-reason", item.trouble && "is-bad")}>{why}</span>}
        <span className="av-row-number" title={numbers ? `Incoming calls: ${numbers}` : undefined}>{calls}{failed && <em>{calls && " "}{failed}</em>}</span>
        <span className="av-row-number is-use" title="CPU">{n.cpu !== undefined && !isOff(s) && cpuOf(n.cpu)}</span>
        <span className="av-row-number is-use" title="Memory">{n.memory !== undefined && !isOff(s) && memoryOf(n.memory)}</span>
      </button>
    );
  };
  const part = (key: string, name: string, head: ReactNode, items: ReactNode) => <div key={key} role="group" aria-label={name}><div className="av-list-head">{head}</div>{items}</div>;
  return (
    <div className="av-list" ref={at} role="listbox" aria-label="Application" onKeyDown={keys}>
      {found && groups.length > 0 && <p className="av-list-found" role="status">{count(found.length, "match", "matches")}</p>}
      {wrong.length > 0 && part("!", "Needs attention", <><b>Needs attention</b><i /><span>{wrong.length}</span></>, wrong.map((i) => row(i, rowId(i.id, true), scene.groups.find((g) => g.id === i.group)?.name)))}
      {groups.map(({ key, g, name, items }) => {
        const worst = WORST.map((w) => items.find((i) => i.trouble === w)).find(Boolean);
        return part(key, name, <><GroupIcon kind={g?.kind} /><b>{name}</b>{worst && <Mark state={worst.state} />}{g?.where && <span className="av-list-where">{g.where}</span>}<i />{g && <span className="av-list-count">{gist(items.map((i) => i.node!))}</span>}</>, items.map((i) => row(i)));
      })}
      {!groups.length && <p className="av-none">Nothing here matches. Clear the search to see everything.</p>}
    </div>
  );
}
